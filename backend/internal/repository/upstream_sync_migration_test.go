package repository

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Only the named disposable localhost DB is accepted. The baseline directory
// contains the unchanged SQL files extracted from the pre-merge checkpoint.
func TestUpstreamSyncUpgradeFromCheckpoint(t *testing.T) {
	dsn := os.Getenv("UPSTREAM_SYNC_UPGRADE_TEST_DSN")
	baseline := os.Getenv("UPSTREAM_SYNC_BASELINE_DIR")
	if dsn == "" || baseline == "" {
		t.Skip("set disposable upgrade DSN and baseline migration directory")
	}
	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	require.Equal(t, "upstream_sync_upgrade_test", strings.TrimPrefix(parsed.Path, "/"))
	require.Contains(t, []string{"localhost", "127.0.0.1"}, parsed.Hostname())
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	require.NoError(t, applyMigrationsFS(ctx, db, os.DirFS(baseline)))
	var oldChecksums string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT string_agg(filename||':'||checksum,',' ORDER BY filename) FROM schema_migrations`).Scan(&oldChecksums))
	_, err = db.ExecContext(ctx, `CREATE TABLE checkpoint_migrations AS SELECT * FROM schema_migrations`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO users(email,password_hash,balance) VALUES('upgrade-preserve@local.test','fixture',17.25)`)
	require.NoError(t, err)
	require.NoError(t, ApplyMigrations(ctx, db))
	var changed int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM checkpoint_migrations c LEFT JOIN schema_migrations m USING(filename) WHERE m.filename IS NULL OR m.checksum<>c.checksum`).Scan(&changed))
	require.Zero(t, changed, "existing migration identities and checksums must remain intact")
	var balance float64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT balance FROM users WHERE email='upgrade-preserve@local.test'`).Scan(&balance))
	require.Equal(t, 17.25, balance)
	var extraGroups, affiliate, ultrafast int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.columns WHERE table_name='api_keys' AND column_name='extra_group_ids'`).Scan(&extraGroups))
	require.Equal(t, 1, extraGroups)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.tables WHERE table_name='affiliate_reward_grants'`).Scan(&affiliate))
	require.Equal(t, 1, affiliate)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.columns WHERE table_name='groups' AND column_name='force_openai_ultrafast'`).Scan(&ultrafast))
	require.Equal(t, 1, ultrafast)
	var newCount int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE filename NOT IN(SELECT filename FROM checkpoint_migrations)`).Scan(&newCount))
	require.Equal(t, 5, newCount)
	require.NoError(t, ApplyMigrations(ctx, db), "upgrade must be idempotent")
	t.Logf("preserved baseline checksums (%d bytes), user balance and fork schema; applied %d official migrations", len(oldChecksums), newCount)
}
