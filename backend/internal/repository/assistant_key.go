package repository

import (
	"context"
	"database/sql"
	"encoding/json"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/assistant"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

// One unique action, full multi-group key and typed (secret-free) receipt
// commit together. Redis is only the short-lived gate, never the commit log.
func (s *assistantStore) WriteKey(ctx context.Context, a assistant.AuthSubject, id string, p assistant.KeyPayload, key string, maxActive int64) (assistant.Receipt, error) {
	var receipt assistant.Receipt
	if !a.Valid() || !assistant.ValidID(id) || !assistant.ValidName(p.Name) || len(p.GroupIDs) == 0 || len(p.GroupIDs) > service.MaxAPIKeyGroups || len(key) <= 4 {
		return receipt, assistant.ErrInvalid
	}
	tx, e := s.client.Tx(ctx)
	if e != nil {
		return receipt, e
	}
	defer func() { _ = tx.Rollback() }()
	driver := tx.Client().Driver()
	hash := s.mac("create_key", id)
	e = driver.Exec(ctx, `INSERT INTO idempotency_records(scope,idempotency_key_hash,request_fingerprint,status,expires_at)
 VALUES('assistant.create_key',$1,$2,'processing',NOW()+INTERVAL '1 day')`, []any{hash, s.mac(a, p)}, nil)
	if e != nil {
		return receipt, e
	}
	// Serialise competing assistant confirmations on the user row. All
	// near-write reads use this transaction, including the active key count.
	tc := tx.Client()
	if err := checkAssistantBinding(ctx, tc, a, p, maxActive); err != nil {
		return receipt, err
	}
	rec := &service.APIKey{UserID: a.UserID, Name: p.Name, Key: key, Status: service.StatusActive, GroupID: &p.GroupIDs[0], ExtraGroupIDs: p.GroupIDs[1:]}
	if e := NewAPIKeyRepository(s.client, s.db).Create(dbent.NewTxContext(ctx, tx), rec); e != nil {
		return receipt, e
	}
	keyID := rec.ID
	receipt = assistant.Receipt{ID: keyID, Name: p.Name, Groups: p.GroupIDs, Suffix: key[len(key)-4:], Status: "succeeded"}
	body, e := json.Marshal(receipt)
	if e != nil {
		return receipt, e
	}
	var result sql.Result
	e = driver.Exec(ctx, `UPDATE idempotency_records SET status='succeeded',response_status=200,response_body=$1,updated_at=NOW()
 WHERE scope='assistant.create_key' AND idempotency_key_hash=$2`, []any{string(body), hash}, &result)
	if e != nil {
		return receipt, e
	}
	if n, e := result.RowsAffected(); e != nil || n != 1 {
		return receipt, assistant.ErrUnavailable
	}
	if err := tx.Commit(); err != nil {
		return assistant.Receipt{}, assistant.ErrCommitUnknown
	}
	return receipt, nil
}
func (s *assistantStore) Replay(ctx context.Context, a assistant.AuthSubject, id string, p assistant.KeyPayload) (assistant.Receipt, error) {
	var r assistant.Receipt
	if !a.Valid() {
		return r, assistant.ErrInvalid
	}
	var raw []byte
	e := s.db.QueryRowContext(ctx, `SELECT response_body FROM idempotency_records WHERE scope='assistant.create_key' AND idempotency_key_hash=$1 AND request_fingerprint=$2 AND status='succeeded' AND expires_at>NOW()`, s.mac("create_key", id), s.mac(a, p)).Scan(&raw)
	if e != nil {
		return r, e
	}
	return r, json.Unmarshal(raw, &r)
}

func checkAssistantBinding(ctx context.Context, tc *dbent.Client, a assistant.AuthSubject, p assistant.KeyPayload, maxActive int64) error {
	rows, err := tc.QueryContext(ctx, `SELECT restrict_public_groups FROM users WHERE id=$1 AND deleted_at IS NULL AND role=$2 AND status=$3 FOR UPDATE`, a.UserID, service.RoleUser, service.StatusActive)
	if err != nil {
		return err
	}
	var restrict bool
	if !rows.Next() {
		_ = rows.Close()
		return assistant.ErrStale
	}
	err = rows.Scan(&restrict)
	_ = rows.Close()
	if err != nil {
		return err
	}
	rows, err = tc.QueryContext(ctx, `SELECT g.id FROM groups g WHERE g.id=ANY($2::bigint[]) AND g.status='active' AND g.deleted_at IS NULL AND
 CASE WHEN g.subscription_type=$3 THEN EXISTS (SELECT 1 FROM user_subscriptions sub
 WHERE sub.user_id=$1 AND sub.group_id=g.id AND sub.deleted_at IS NULL AND sub.status='active' AND sub.expires_at>clock_timestamp())
 ELSE (NOT $4 AND NOT g.is_exclusive) OR EXISTS (SELECT 1 FROM user_allowed_groups ag WHERE ag.user_id=$1 AND ag.group_id=g.id)
 END ORDER BY g.id FOR SHARE`, a.UserID, pq.Array(p.GroupIDs), service.SubscriptionTypeSubscription, restrict)
	if err != nil {
		return err
	}
	n := 0
	for rows.Next() {
		n++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if n != len(p.GroupIDs) {
		return assistant.ErrStale
	}
	if maxActive > 0 {
		rows, err = tc.QueryContext(ctx, `SELECT count(*) FROM api_keys WHERE user_id=$1 AND deleted_at IS NULL`, a.UserID)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		var count int64
		if !rows.Next() {
			return assistant.ErrUnavailable
		}
		if err = rows.Scan(&count); err != nil {
			return err
		}
		if count >= maxActive {
			return service.ErrAPIKeyCountExceeded
		}
	}
	return nil
}
