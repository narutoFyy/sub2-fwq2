-- Run with psql -X -v ON_ERROR_STOP=1; defaults to a rollback preview.
-- Pass -v apply=true only after a verified database backup.
-- Save stdout in a mode-600 file: the before record supports a scoped rollback.
\set ON_ERROR_STOP on
\if :{?apply}
\else
\set apply false
\endif

BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '30s';

CREATE TEMP TABLE gpt62_before (
    id BIGINT PRIMARY KEY,
    old_mapping JSONB NOT NULL,
    old_updated_at TIMESTAMPTZ,
    protected_hash TEXT NOT NULL
) ON COMMIT DROP;

INSERT INTO gpt62_before (id, old_mapping, old_updated_at, protected_hash)
SELECT a.id,
       a.credentials->'model_mapping',
       a.updated_at,
       md5((to_jsonb(a) - 'credentials' - 'updated_at')::text
           || (a.credentials - 'model_mapping')::text)
FROM accounts a
WHERE a.platform = 'openai'
  AND a.deleted_at IS NULL
  AND jsonb_typeof(a.credentials->'model_mapping') = 'object'
  AND EXISTS (
      SELECT 1
      FROM jsonb_each_text(CASE
          WHEN jsonb_typeof(a.credentials->'model_mapping') = 'object'
          THEN a.credentials->'model_mapping' ELSE '{}'::jsonb END) m
      WHERE (m.key ~ '^gpt-[0-9]' OR m.value ~ '^gpt-[0-9]')
        AND m.key !~ '(image|audio|realtime|codex-spark)'
        AND m.value !~ '(image|audio|realtime|codex-spark)'
  )
  AND NOT (a.credentials->'model_mapping' ?& ARRAY['gpt-6.2-sol', 'gpt-6.2-astra'])
ORDER BY a.id
FOR UPDATE OF a;

SELECT jsonb_build_object('kind', 'before', 'records', COALESCE(json_agg(b ORDER BY b.id), '[]'::json))
FROM gpt62_before b;

-- Existing exact mappings win; only missing GPT-6.2 source keys are added.
UPDATE accounts a
SET credentials = jsonb_set(
        a.credentials,
        '{model_mapping}',
        '{"gpt-6.2-sol":"gpt-6.2-sol","gpt-6.2-astra":"gpt-6.2-astra"}'::jsonb || b.old_mapping,
        true),
    updated_at = NOW()
FROM gpt62_before b
WHERE a.id = b.id;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM gpt62_before b JOIN accounts a ON a.id = b.id
        WHERE a.credentials->'model_mapping' IS DISTINCT FROM
              ('{"gpt-6.2-sol":"gpt-6.2-sol","gpt-6.2-astra":"gpt-6.2-astra"}'::jsonb || b.old_mapping)
           OR b.protected_hash IS DISTINCT FROM
              md5((to_jsonb(a) - 'credentials' - 'updated_at')::text
                  || (a.credentials - 'model_mapping')::text)
    ) THEN
        RAISE EXCEPTION 'GPT-6.2 backfill changed protected fields or existing mappings';
    END IF;
END $$;

INSERT INTO scheduler_outbox (event_type, account_id, payload)
SELECT 'account_changed', id, NULL FROM gpt62_before;

SELECT jsonb_build_object(
    'kind', 'summary',
    'changed', (SELECT count(*) FROM gpt62_before),
    'by_type_status', (SELECT COALESCE(json_agg(r), '[]'::json) FROM (
        SELECT a.type, a.status, count(*)
        FROM accounts a JOIN gpt62_before b ON b.id = a.id
        GROUP BY a.type, a.status ORDER BY a.type, a.status
    ) r),
    'protected_fields_unchanged', true,
    'existing_mappings_preserved', true
);

\if :apply
COMMIT;
\else
ROLLBACK;
\endif
