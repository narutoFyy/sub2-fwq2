package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"sort"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/assistant"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

type assistantStore struct {
	db     *sql.DB
	client *dbent.Client
	redis  *redis.Client
	secret []byte
}

func NewAssistantStore(db *sql.DB, client *dbent.Client, rdb *redis.Client, cfg *config.Config) assistant.Store {
	return &assistantStore{db, client, rdb, []byte(cfg.JWT.Secret)}
}

// Only completed, net-paid orders qualify. Credits, admin adjustments and
// unverified codes (including codes used to fulfill orders) are not evidence.
func (s *assistantStore) Paid(ctx context.Context, a assistant.AuthSubject) (bool, error) {
	if !a.Valid() {
		return false, assistant.ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT o.amount,o.pay_amount,COALESCE(o.refund_amount,0),
 COALESCE(o.provider_snapshot->>'currency',''),COALESCE(r.detail,'')
 FROM payment_orders o LEFT JOIN payment_audit_logs r ON r.order_id=o.id::text AND r.action='REFUND_SUCCESS'
 WHERE o.user_id=$1 AND o.order_type='balance' AND o.status IN ('COMPLETED','PARTIALLY_REFUNDED')
 AND o.paid_at IS NOT NULL AND o.completed_at IS NOT NULL AND o.pay_amount>0
 AND o.amount>COALESCE(o.bonus_amount,0) AND o.amount>COALESCE(o.refund_amount,0)`, a.UserID)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var amount, paid, refund float64
		var currency, detail string
		if err = rows.Scan(&amount, &paid, &refund, &currency, &detail); err != nil {
			return false, err
		}
		// Legacy success audits contain only refundAmount (credited units).
		var audit struct {
			GatewayAmount *float64 `json:"gatewayAmount"`
		}
		if detail != "" && json.Unmarshal([]byte(detail), &audit) != nil {
			continue
		}
		if service.AssistantNetPaid(amount, paid, refund, currency, audit.GatewayAmount) > 0 {
			return true, nil
		}
	}
	return false, rows.Err()
}

// Frozen funds have already left users.balance. Never thaw or expire a grant here.
func (s *assistantStore) Balance(ctx context.Context, a assistant.AuthSubject) (b assistant.Balance, err error) {
	if !a.Valid() {
		return b, assistant.ErrInvalid
	}
	err = s.db.QueryRowContext(ctx, `SELECT u.balance::numeric(30,8)::text,u.frozen_balance::numeric(30,8)::text,
 CASE WHEN ua.trial_bonus_status='active' AND ua.trial_expires_at<=NOW() THEN 'expired'
 WHEN ua.trial_bonus_status IN ('active','used','expired') THEN ua.trial_bonus_status
 WHEN ua.trial_bonus_status IS NULL OR ua.trial_bonus_status='none' THEN 'none' ELSE 'unavailable' END,
 CASE WHEN ua.trial_bonus_status='active' AND (ua.trial_expires_at IS NULL OR ua.trial_expires_at>NOW())
 THEN greatest(0,ua.trial_bonus_amount-ua.trial_consumed_amount-ua.trial_expired_amount-h.reserved)
 ELSE 0 END::numeric(30,8)::text,h.reserved::numeric(30,8)::text,ua.trial_expires_at,
 COALESCE(ua.trial_bonus_status='active' AND ua.trial_expires_at<=NOW(),false)
 FROM users u LEFT JOIN user_affiliates ua ON ua.user_id=u.id
 CROSS JOIN LATERAL (SELECT COALESCE(SUM(trial_reserved_amount),0) reserved
 FROM usage_billing_batch_image_holds WHERE user_id=u.id AND status='reserved') h
 WHERE u.id=$1 AND u.deleted_at IS NULL`, a.UserID).Scan(&b.Amount, &b.Frozen, &b.Trial.State, &b.Trial.Remaining, &b.Trial.Reserved, &b.Trial.Expires, &b.Pending)
	return
}

func (s *assistantStore) Usage(ctx context.Context, a assistant.AuthSubject, from, to time.Time, limit int) (assistant.Usage, error) {
	u := assistant.Usage{From: from, To: to, Actual: "0.00000000", Recent: []assistant.Use{}}
	if !a.Valid() || limit < 0 || limit > 5 || to.Sub(from) > 7*24*time.Hour {
		return u, assistant.ErrInvalid
	}
	rows, e := s.db.QueryContext(ctx, `SELECT count(*) OVER (),sum(input_tokens) OVER (),sum(output_tokens) OVER (),
 sum(cache_read_tokens+cache_creation_tokens) OVER (), (sum(actual_cost) OVER ())::numeric(30,8)::text,
 created_at,CASE billing_type WHEN 0 THEN 'balance' WHEN 1 THEN 'subscription' ELSE 'other' END,
 actual_cost::numeric(30,8)::text,requested_model
 FROM usage_logs WHERE user_id=$1 AND created_at>=$2 AND created_at<$3 ORDER BY created_at DESC,id DESC LIMIT $4`, a.UserID, from, to, max(1, limit))
	if e != nil {
		return u, e
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var use assistant.Use
		if e = rows.Scan(&u.Requests, &u.Input, &u.Output, &u.Cache, &u.Actual, &use.At, &use.Billing, &use.Actual, &use.Model); e != nil {
			return u, e
		}
		if use.Model != nil && !assistant.PublicModel(*use.Model) {
			use.Model = nil
		}
		if limit > 0 {
			u.Recent = append(u.Recent, use)
		}
	}
	return u, rows.Err()
}
func (s *assistantStore) Failures(ctx context.Context, a assistant.AuthSubject, from, to time.Time, limit int) ([]assistant.Failure, error) {
	if !a.Valid() || limit < 1 || limit > 5 || to.Sub(from) > 7*24*time.Hour {
		return nil, assistant.ErrInvalid
	}
	rows, e := s.db.QueryContext(ctx, `SELECT error_phase,error_type,COALESCE(status_code,0),count(*)
 FROM ops_error_logs WHERE user_id=$1 AND created_at>=$2 AND created_at<$3 AND (status_code>=400 OR error_type='cyber_policy')
 GROUP BY 1,2,3`, a.UserID, from, to)
	if e != nil {
		return nil, e
	}
	defer func() { _ = rows.Close() }()
	counts := map[assistant.Failure]int{}
	for rows.Next() {
		var phase, kind string
		var state, n int
		if e = rows.Scan(&phase, &kind, &state, &n); e != nil {
			return nil, e
		}
		if state < 100 || state > 599 {
			state = 0
		}
		f := assistant.Failure{Category: service.MapUserErrorCategory(phase, kind), Status: state, Help: "support"}
		switch f.Category {
		case "upstream", "internal", "service_unavailable":
			f.Category = "service_unavailable"
			f.Retry = true
		case "cyber":
			f.Category = "policy"
		case "auth":
			f.Help = "check_key"
		case "quota":
			f.Help = "check_balance"
		case "invalid_request":
			f.Help = "check_config"
		case "rate_limit":
			f.Help = "wait"
			f.Retry = true
		}
		counts[f] += n
	}
	out := make([]assistant.Failure, 0, len(counts))
	for f, n := range counts {
		f.Count = n
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		if out[i].Status != out[j].Status {
			return out[i].Status < out[j].Status
		}
		return out[i].Category < out[j].Category
	})
	return out[:min(limit, len(out))], rows.Err()
}
