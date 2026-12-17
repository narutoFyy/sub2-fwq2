package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

// gachaRepository 实现每日抽卡的数据访问。
// 涉及余额时先锁 users 行，再取用户抽卡锁、全局咨询锁（免费预算 / UR 库存）和抽卡记录行锁。
type gachaRepository struct {
	client    *dbent.Client
	winsMu    sync.Mutex
	winIDs    []int64
	winsUntil time.Time
}

func NewGachaRepository(client *dbent.Client) service.GachaRepository {
	return &gachaRepository{client: client}
}

var ErrGachaTransactionIsolation = errors.New("gacha requires READ COMMITTED isolation")

func (r *gachaRepository) withTx(ctx context.Context, fn func(txCtx context.Context, q affiliateQueryExecer) error) error {
	reuse := func(client *dbent.Client) error {
		var level string
		if err := gachaScanRow(ctx, client, "SHOW transaction_isolation", nil, &level); err != nil {
			return err
		}
		if level != "read committed" {
			return ErrGachaTransactionIsolation
		}
		return fn(ctx, client)
	}
	if tx := dbent.TxFromContext(ctx); tx != nil {
		return reuse(tx.Client())
	}
	tx, err := r.client.Tx(ctx)
	if errors.Is(err, dbent.ErrTxStarted) {
		return reuse(r.client)
	}
	if err != nil {
		return fmt.Errorf("begin gacha transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// 先锁后读必须取得新快照，不能沿用等待全局锁之前的快照。
	if _, err := tx.Client().ExecContext(ctx, "SET TRANSACTION ISOLATION LEVEL READ COMMITTED"); err != nil {
		return err
	}
	txCtx := dbent.NewTxContext(ctx, tx)
	if err := fn(txCtx, tx.Client()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit gacha transaction: %w", err)
	}
	return nil
}

func lockGachaKeyTx(ctx context.Context, q affiliateQueryExecer, key string) error {
	if _, err := q.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::text, 0))`, key); err != nil {
		return fmt.Errorf("lock %s: %w", key, err)
	}
	return nil
}

func lockGachaUserTx(ctx context.Context, q affiliateQueryExecer, userID int64) error {
	return lockGachaKeyTx(ctx, q, fmt.Sprintf("gacha_user:%d", userID))
}

// 充值和退款可能已经更新了余额才来发券或收券。抽卡和回收奖励也按这个顺序加锁，
// 避免持有抽卡锁等待余额行，与持有余额行等待抽卡锁的事务死锁。
func lockGachaBalanceTx(ctx context.Context, q affiliateQueryExecer, userID int64) error {
	if _, err := q.ExecContext(ctx, `SELECT id FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID); err != nil {
		return fmt.Errorf("lock gacha balance: %w", err)
	}
	return lockGachaUserTx(ctx, q, userID)
}

// gachaRecharge30dSQL：近 30 天充值额 = 卡密/站内支付（余额兑换码）+ 后台加款，扣掉站内支付已经退成功的部分。
// 只认 REFUNDED / PARTIALLY_REFUNDED：退款申请中、退款失败的订单不扣。
const gachaRecharge30dSQL = `
SELECT COALESCE(SUM(rc.value), 0) - COALESCE(SUM(po.refund_amount), 0)
FROM redeem_codes rc
LEFT JOIN payment_orders po ON po.recharge_code = rc.code AND po.refund_amount > 0
       AND po.status IN ('` + payment.OrderStatusRefunded + `', '` + payment.OrderStatusPartiallyRefunded + `')
WHERE rc.used_by = $1
  AND rc.status = 'used'
  AND rc.type IN ($2, $3)
  AND rc.value > 0
  AND rc.used_at > $4`

func queryGachaRecharge30d(ctx context.Context, q affiliateQueryExecer, userID int64, now time.Time) (float64, error) {
	var total float64
	err := gachaScanRow(ctx, q, gachaRecharge30dSQL, []any{userID, service.RedeemTypeBalance, service.AdjustmentTypeAdminBalance, now.Add(-30 * 24 * time.Hour)}, &total)
	return total, err
}

func gachaScanRow(ctx context.Context, q affiliateQueryExecer, query string, args []any, dest ...any) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return err
		}
		return sql.ErrNoRows
	}
	if err := rows.Scan(dest...); err != nil {
		return err
	}
	return rows.Close()
}

type gachaGrantSlot struct {
	id        int64
	remaining int
}

// ---------- 抽卡 ----------

func (r *gachaRepository) Draw(ctx context.Context, in service.GachaDrawInput, planner func(service.GachaDrawSnapshot) (*service.GachaDrawPlan, error)) (*service.GachaDrawCommitted, error) {
	var out *service.GachaDrawCommitted
	err := r.withTx(ctx, func(txCtx context.Context, q affiliateQueryExecer) error {
		if err := lockGachaBalanceTx(txCtx, q, in.UserID); err != nil {
			return err
		}
		switch in.Mode {
		case service.GachaPoolFree:
			if err := lockGachaKeyTx(txCtx, q, "gacha_free_budget"); err != nil {
				return err
			}
		case service.GachaPoolTen:
			if err := lockGachaKeyTx(txCtx, q, "gacha_ur_stock"); err != nil {
				return err
			}
		}

		snap := service.GachaDrawSnapshot{Now: in.Now}
		var totalDraws int
		if err := gachaScanRow(txCtx, q, `SELECT pity_count, total_draws FROM gacha_user_state WHERE user_id = $1`, []any{in.UserID}, &snap.PityCount, &totalDraws); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("load gacha state: %w", err)
		}

		grants, err := lockAvailableGachaGrantsTx(txCtx, q, in.UserID, in.Now)
		if err != nil {
			return err
		}
		for _, g := range grants {
			snap.TicketsAvailable += g.remaining
		}

		if in.Mode == service.GachaPoolFree {
			if snap.FreeEligibleAmount, err = queryGachaRecharge30d(txCtx, q, in.UserID, in.Now); err != nil {
				return fmt.Errorf("load recharge 30d: %w", err)
			}
			var drawn int
			if err := gachaScanRow(txCtx, q, `SELECT COUNT(*) FROM gacha_draws WHERE user_id = $1 AND pool = 'free' AND draw_day = $2::date`, []any{in.UserID, in.Day}, &drawn); err != nil {
				return fmt.Errorf("check free draw: %w", err)
			}
			snap.FreeDrawnToday = drawn > 0
			if err := gachaScanRow(txCtx, q, `SELECT COALESCE(SUM(reward_amount), 0) FROM gacha_draws WHERE pool = 'free' AND draw_day = $1::date`, []any{in.Day}, &snap.FreeBudgetUsed); err != nil {
				return fmt.Errorf("load free budget: %w", err)
			}
		}
		if in.Mode == service.GachaPoolTen {
			if err := gachaScanRow(txCtx, q, `SELECT COUNT(*) FROM gacha_ur_vouchers WHERE issue_month = $1 AND status <> 'revoked'`, []any{in.Month}, &snap.URIssuedThisMonth); err != nil {
				return fmt.Errorf("load ur stock: %w", err)
			}
		}

		plan, err := planner(snap)
		if err != nil {
			return err
		}

		// 按到期时间先后扣券，第 i 张卡对应第 i 张券
		slotGrant := make([]*int64, len(plan.Outcomes))
		if plan.TicketsUsed > 0 {
			need := plan.TicketsUsed
			slot := 0
			for _, g := range grants {
				if need == 0 {
					break
				}
				take := g.remaining
				if take > need {
					take = need
				}
				res, err := q.ExecContext(txCtx, `UPDATE gacha_ticket_grants SET remaining = remaining - $2, updated_at = NOW() WHERE id = $1 AND remaining >= $2`, g.id, take)
				if err != nil {
					return fmt.Errorf("consume tickets: %w", err)
				}
				if n, _ := res.RowsAffected(); n != 1 {
					return service.ErrGachaNotEnoughTickets
				}
				gid := g.id
				for k := 0; k < take && slot < len(slotGrant); k++ {
					slotGrant[slot] = &gid
					slot++
				}
				need -= take
			}
			if need > 0 {
				return service.ErrGachaNotEnoughTickets
			}
		}

		records := make([]service.GachaDrawRecord, 0, len(plan.Outcomes))
		var voucherIDs []int64
		for i, o := range plan.Outcomes {
			rec := service.GachaDrawRecord{
				UserID:        in.UserID,
				BatchID:       in.BatchID,
				Pool:          plan.Mode,
				Slot:          o.Slot,
				GrantID:       slotGrant[i],
				CardID:        o.CardID,
				Rarity:        o.Rarity,
				Reward:        o.Reward,
				PityTriggered: o.PityTriggered,
				URConverted:   o.URConverted,
				Status:        service.GachaDrawStatusGranted,
				DrawDay:       in.Day,
			}
			if err := gachaScanRow(txCtx, q, `
INSERT INTO gacha_draws (user_id, batch_id, pool, slot, grant_id, card_id, rarity, reward_amount, pity_triggered, ur_converted, status, draw_day, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 'granted', $11::date, $12)
RETURNING id, created_at`,
				[]any{in.UserID, in.BatchID, plan.Mode, o.Slot, nullableInt64Arg(slotGrant[i]), o.CardID, o.Rarity, o.Reward, o.PityTriggered, o.URConverted, in.Day, in.Now},
				&rec.ID, &rec.CreatedAt); err != nil {
				if isUniqueViolation(err) && plan.Mode == service.GachaPoolFree {
					return service.ErrGachaFreeAlreadyDrawn
				}
				return fmt.Errorf("insert gacha draw: %w", err)
			}
			if o.URVoucher {
				var vid int64
				if err := gachaScanRow(txCtx, q, `
INSERT INTO gacha_ur_vouchers (user_id, draw_id, status, issue_month, created_at, updated_at)
VALUES ($1, $2, 'pending', $3, NOW(), NOW())
RETURNING id`, []any{in.UserID, rec.ID, in.Month}, &vid); err != nil {
					return fmt.Errorf("insert ur voucher: %w", err)
				}
				rec.URVoucherID = &vid
				voucherIDs = append(voucherIDs, vid)
			}
			records = append(records, rec)
		}

		if plan.TotalReward > 0 {
			res, err := q.ExecContext(txCtx, `UPDATE users SET balance = balance + $1, updated_at = NOW() WHERE id = $2 AND deleted_at IS NULL`, plan.TotalReward, in.UserID)
			if err != nil {
				return fmt.Errorf("credit gacha reward: %w", err)
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return service.ErrUserNotFound
			}
		}

		if _, err := q.ExecContext(txCtx, `
INSERT INTO gacha_user_state (user_id, pity_count, total_draws, created_at, updated_at)
VALUES ($1, $2, $3, NOW(), NOW())
ON CONFLICT (user_id) DO UPDATE
SET pity_count = EXCLUDED.pity_count,
    total_draws = gacha_user_state.total_draws + $3,
    updated_at = NOW()`, in.UserID, plan.NewPityCount, len(plan.Outcomes)); err != nil {
			return fmt.Errorf("update gacha state: %w", err)
		}

		out = &service.GachaDrawCommitted{
			Records:          records,
			TicketsAvailable: snap.TicketsAvailable - plan.TicketsUsed,
			PityCount:        plan.NewPityCount,
			TotalReward:      plan.TotalReward,
			VoucherIDs:       voucherIDs,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func lockAvailableGachaGrantsTx(ctx context.Context, q affiliateQueryExecer, userID int64, now time.Time) ([]gachaGrantSlot, error) {
	rows, err := q.QueryContext(ctx, `
SELECT id, remaining
FROM gacha_ticket_grants
WHERE user_id = $1 AND status = 'active' AND remaining > 0 AND expires_at > $2
ORDER BY expires_at, id
FOR UPDATE`, userID, now)
	if err != nil {
		return nil, fmt.Errorf("lock gacha tickets: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []gachaGrantSlot
	for rows.Next() {
		var g gachaGrantSlot
		if err := rows.Scan(&g.id, &g.remaining); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// ---------- 用户侧查询 ----------

const gachaDrawColumns = `d.id, d.user_id, COALESCE(u.email, ''), d.batch_id, d.pool, d.slot, d.grant_id, d.card_id, d.rarity,
       d.reward_amount, d.pity_triggered, d.ur_converted, v.id, d.status, to_char(d.draw_day, 'YYYY-MM-DD'), d.created_at`

const gachaDrawFrom = `
FROM gacha_draws d
LEFT JOIN users u ON u.id = d.user_id
LEFT JOIN gacha_ur_vouchers v ON v.draw_id = d.id`

func scanGachaDraws(rows *sql.Rows) ([]service.GachaDrawRecord, error) {
	defer func() { _ = rows.Close() }()
	out := []service.GachaDrawRecord{}
	for rows.Next() {
		var rec service.GachaDrawRecord
		var grantID, voucherID sql.NullInt64
		if err := rows.Scan(&rec.ID, &rec.UserID, &rec.UserEmail, &rec.BatchID, &rec.Pool, &rec.Slot, &grantID, &rec.CardID, &rec.Rarity,
			&rec.Reward, &rec.PityTriggered, &rec.URConverted, &voucherID, &rec.Status, &rec.DrawDay, &rec.CreatedAt); err != nil {
			return nil, err
		}
		if grantID.Valid {
			v := grantID.Int64
			rec.GrantID = &v
		}
		if voucherID.Valid {
			v := voucherID.Int64
			rec.URVoucherID = &v
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (r *gachaRepository) GetUserStatus(ctx context.Context, userID int64, now, dayStart time.Time) (*service.GachaUserStatusData, error) {
	data := &service.GachaUserStatusData{}
	day := dayStart.Format("2006-01-02")

	var dismissed bool
	if err := gachaScanRow(ctx, r.client, `SELECT pity_count, total_draws, intro_dismissed_at IS NOT NULL FROM gacha_user_state WHERE user_id = $1`,
		[]any{userID}, &data.PityCount, &data.TotalDraws, &dismissed); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("load gacha state: %w", err)
	}
	data.IntroDismissed = dismissed

	rows, err := r.client.QueryContext(ctx, `
SELECT expires_at, remaining
FROM gacha_ticket_grants
WHERE user_id = $1 AND status = 'active' AND remaining > 0 AND expires_at > $2
ORDER BY expires_at, id`, userID, now)
	if err != nil {
		return nil, fmt.Errorf("load gacha tickets: %w", err)
	}
	var earliestDay string
	for rows.Next() {
		var exp time.Time
		var remaining int
		if err := rows.Scan(&exp, &remaining); err != nil {
			_ = rows.Close()
			return nil, err
		}
		data.TicketsAvailable += remaining
		expDay := exp.In(dayStart.Location()).Format("2006-01-02")
		if data.NextExpiryAt == nil {
			e := exp
			data.NextExpiryAt = &e
			earliestDay = expDay
		}
		if expDay == earliestDay {
			data.NextExpiryCount += remaining
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	freeRows, err := r.client.QueryContext(ctx, `SELECT `+gachaDrawColumns+gachaDrawFrom+`
WHERE d.user_id = $1 AND d.pool = 'free' AND d.draw_day = $2::date
LIMIT 1`, userID, day)
	if err != nil {
		return nil, fmt.Errorf("load today free draw: %w", err)
	}
	free, err := scanGachaDraws(freeRows)
	if err != nil {
		return nil, err
	}
	if len(free) > 0 {
		data.TodayFree = &free[0]
	}

	if data.Recharge30d, err = queryGachaRecharge30d(ctx, r.client, userID, now); err != nil {
		return nil, fmt.Errorf("load recharge 30d: %w", err)
	}
	if err := gachaScanRow(ctx, r.client, `SELECT COALESCE(SUM(reward_amount), 0) FROM gacha_draws WHERE pool = 'free' AND draw_day = $1::date`, []any{day}, &data.FreeBudgetUsed); err != nil {
		return nil, fmt.Errorf("load free budget: %w", err)
	}
	if err := gachaScanRow(ctx, r.client, `SELECT COUNT(DISTINCT card_id) FROM gacha_draws WHERE user_id = $1 AND status = 'granted' AND card_id > 0`, []any{userID}, &data.CollectedCards); err != nil {
		return nil, fmt.Errorf("load collection count: %w", err)
	}
	if err := gachaScanRow(ctx, r.client, `
SELECT COALESCE(SUM(quantity) FILTER (WHERE status <> 'revoked'), 0),
       COALESCE(SUM(quantity) FILTER (WHERE source = $2 AND created_at >= $4), 0),
       COALESCE((SELECT trial_grant_paused FROM user_affiliates WHERE user_id = $1), false)
FROM gacha_ticket_grants
WHERE user_id = $1 AND source IN ($2, $3)`, []any{userID, service.GachaSourceInvite, service.GachaSourceInvitePaid, dayStart},
		&data.InviteTickets, &data.InviteRegisterToday, &data.InviteRegisterPaused); err != nil {
		return nil, fmt.Errorf("load invite tickets: %w", err)
	}
	return data, nil
}

// Cache only candidate IDs, never a prize or user data. Recheck revocations
// on every read, including refunds committed by another application node.
func (r *gachaRepository) recentWinIDs(ctx context.Context) ([]int64, error) {
	r.winsMu.Lock()
	defer r.winsMu.Unlock()
	if time.Now().Before(r.winsUntil) {
		return r.winIDs, nil
	}
	// Bound the sort even when a large number of low-tier cards are drawn.
	rows, err := r.client.QueryContext(ctx, `
SELECT id FROM (
 SELECT id, rarity, created_at, status, reward_amount
 FROM gacha_draws WHERE created_at >= NOW() - INTERVAL '7 days'
 ORDER BY created_at DESC, id DESC LIMIT 512
) recent
WHERE status = 'granted' AND (reward_amount > 0 OR rarity = 'UR')
ORDER BY (rarity IN ('SSR','UR')) DESC, created_at DESC, id DESC LIMIT 24`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	ids := make([]int64, 0, 24)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	r.winIDs, r.winsUntil = ids, time.Now().Add(15*time.Second)
	return ids, nil
}

// Match GetUserStatus's spendable and daily-cap predicates. Revoking a signup
// grant removes spendable tickets but does not restore that day's quota.
func (r *gachaRepository) GetGachaActivity(ctx context.Context, userID int64, now, dayStart time.Time, previewCode string) (*service.GachaActivity, error) {
	data := &service.GachaActivity{}
	err := gachaScanRow(ctx, r.client, `
SELECT COALESCE((SELECT SUM(remaining) FROM gacha_ticket_grants
                   WHERE user_id=$1 AND status='active' AND remaining>0 AND expires_at>$2), 0),
       COALESCE((SELECT SUM(quantity) FROM gacha_ticket_grants
                   WHERE user_id=$1 AND source=$3 AND created_at>=$4), 0),
       COALESCE(a.trial_grant_paused, false),
       COALESCE($5 <> '' AND a.aff_code=$5, false)
FROM (VALUES (1)) AS one(n) LEFT JOIN user_affiliates a ON a.user_id=$1`,
		[]any{userID, now, service.GachaSourceInvite, dayStart, previewCode},
		&data.TicketsAvailable, &data.InviteRegisterToday, &data.InviteRegisterPaused, &data.InviteMatches)
	return data, err
}

// ShareableDraws validates the exact submitted PK set, never scans an unindexed batch.
// A configured zero fallback is a valid historical result, but not a win for the feed.
func (r *gachaRepository) ShareableDraws(ctx context.Context, userID int64, batch string, ids []int64) (bool, error) {
	if userID <= 0 || batch == "" || (len(ids) != 1 && len(ids) != 10) {
		return false, nil
	}
	var valid bool
	err := gachaScanRow(ctx, r.client, `
SELECT count(DISTINCT d.id) = $4 AND count(DISTINCT d.slot) = $4
FROM gacha_draws d
LEFT JOIN gacha_ur_vouchers v ON v.draw_id = d.id AND v.user_id = d.user_id
WHERE d.id = ANY($1) AND d.user_id = $2 AND d.batch_id = $3
  AND (($4 = 1 AND d.pool IN ('free','single')) OR ($4 = 10 AND d.pool = 'ten'))
  AND d.slot BETWEEN 1 AND $4 AND d.status = 'granted' AND d.revoked_at IS NULL
  AND d.card_id BETWEEN 1 AND 51 AND (
    (d.rarity IN ('N','R','SR','SSR') AND NOT d.ur_converted AND d.reward_amount >= 0)
    OR (d.rarity = 'UR' AND d.ur_converted AND d.reward_amount >= 0 AND v.id IS NULL)
    OR (d.rarity = 'UR' AND NOT d.ur_converted AND v.status IN ('pending','delivered')
        AND v.recovery_requested_at IS NULL AND v.recovered_at IS NULL)
  )`, []any{pq.Array(ids), userID, batch, len(ids)}, &valid)
	return valid, err
}

func (r *gachaRepository) RecentWins(ctx context.Context) ([]service.GachaWin, error) {
	ids, err := r.recentWinIDs(ctx)
	if err != nil {
		return nil, err
	}
	wins := make([]service.GachaWin, 0, 8)
	if len(ids) == 0 {
		return wins, nil
	}
	rows, err := r.client.QueryContext(ctx, `
SELECT d.card_id, d.rarity, d.reward_amount, d.ur_converted
FROM gacha_draws d
LEFT JOIN gacha_ur_vouchers v ON v.draw_id = d.id AND v.user_id = d.user_id
WHERE d.id = ANY($1) AND d.card_id BETWEEN 1 AND 51 AND d.status = 'granted' AND d.revoked_at IS NULL
  AND d.created_at >= NOW() - INTERVAL '7 days'
  AND (
    (d.rarity IN ('N','R','SR','SSR') AND NOT d.ur_converted AND d.reward_amount > 0)
    OR (d.rarity = 'UR' AND d.ur_converted AND d.reward_amount > 0 AND v.id IS NULL)
    OR (d.rarity = 'UR' AND NOT d.ur_converted AND v.status IN ('pending','delivered')
        AND v.recovery_requested_at IS NULL AND v.recovered_at IS NULL)
  )
ORDER BY (d.rarity IN ('SSR','UR')) DESC, d.created_at DESC, d.id DESC LIMIT 8`, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var win service.GachaWin
		if err := rows.Scan(&win.CardID, &win.Rarity, &win.Reward, &win.URConverted); err != nil {
			return nil, err
		}
		wins = append(wins, win)
	}
	return wins, rows.Err()
}

func (r *gachaRepository) ListUserDraws(ctx context.Context, userID int64, page, pageSize int) ([]service.GachaDrawRecord, int64, error) {
	return r.ListDraws(ctx, service.GachaAdminFilter{UserID: userID, Page: page, PageSize: pageSize})
}

func (r *gachaRepository) ListUserCollection(ctx context.Context, userID int64) ([]service.GachaCollectionItem, error) {
	rows, err := r.client.QueryContext(ctx, `
SELECT card_id, MAX(rarity), COUNT(*), MIN(created_at)
FROM gacha_draws
WHERE user_id = $1 AND status = 'granted'
GROUP BY card_id
ORDER BY card_id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list gacha collection: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []service.GachaCollectionItem{}
	for rows.Next() {
		var item service.GachaCollectionItem
		if err := rows.Scan(&item.CardID, &item.Rarity, &item.Count, &item.FirstDrawnAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (r *gachaRepository) ListUserGrants(ctx context.Context, userID int64, page, pageSize int) ([]service.GachaTicketGrant, int64, error) {
	return r.ListGrants(ctx, service.GachaAdminFilter{UserID: userID, Page: page, PageSize: pageSize})
}

func (r *gachaRepository) ListUserInvites(ctx context.Context, inviterID int64, threshold float64, page, pageSize int) ([]service.GachaInviteRecord, int64, *service.GachaInviteSummary, error) {
	summary := &service.GachaInviteSummary{}
	if err := gachaScanRow(ctx, r.client, `
SELECT COUNT(*),
       COUNT(*) FILTER (WHERE COALESCE(total_paid_amount, 0) + 1e-9 >= $2)
FROM user_affiliates
WHERE inviter_id = $1`, []any{inviterID, threshold}, &summary.Invited, &summary.PaidReached); err != nil {
		return nil, 0, nil, fmt.Errorf("count gacha invites: %w", err)
	}
	if err := gachaScanRow(ctx, r.client, `
SELECT COALESCE(SUM(quantity), 0)
FROM gacha_ticket_grants
WHERE user_id = $1 AND source IN ($2, $3) AND status <> 'revoked'`, []any{inviterID, service.GachaSourceInvite, service.GachaSourceInvitePaid}, &summary.Tickets); err != nil {
		return nil, 0, nil, fmt.Errorf("sum gacha invite tickets: %w", err)
	}
	out := []service.GachaInviteRecord{}
	if summary.Invited == 0 {
		return out, 0, summary, nil
	}
	rows, err := r.client.QueryContext(ctx, `
SELECT ua.user_id,
       COALESCE(u.email, ''),
       ua.created_at,
       COALESCE(ua.total_paid_amount, 0) + 1e-9 >= $2,
       COALESCE(gr.quantity, 0), COALESCE(gr.status, ''),
       COALESCE(gp.quantity, 0), COALESCE(gp.status, '')
FROM user_affiliates ua
LEFT JOIN users u ON u.id = ua.user_id
LEFT JOIN gacha_ticket_grants gr
       ON gr.source_ref = 'invite:' || ua.user_id::text AND gr.user_id = $1
LEFT JOIN gacha_ticket_grants gp
       ON gp.source_ref = 'invite_paid:' || ua.user_id::text AND gp.user_id = $1
WHERE ua.inviter_id = $1
ORDER BY ua.created_at DESC, ua.user_id DESC
LIMIT $3 OFFSET $4`, inviterID, threshold, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("list gacha invites: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var item service.GachaInviteRecord
		var reached bool
		var regStatus, paidStatus string
		if err := rows.Scan(&item.InviteeID, &item.InviteeEmail, &item.RegisteredAt, &reached,
			&item.RegisterTickets, &regStatus, &item.PaidTickets, &paidStatus); err != nil {
			return nil, 0, nil, err
		}
		item.RegisterStatus = gachaInviteGrantStatus(regStatus, "none")
		fallback := "pending"
		if reached {
			fallback = "none"
		}
		item.PaidStatus = gachaInviteGrantStatus(paidStatus, fallback)
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, nil, err
	}
	return out, int64(summary.Invited), summary, nil
}

// gachaInviteGrantStatus 把券的状态折成给用户看的三态：已送 / 已收回 / fallback（没有这笔券）。
func gachaInviteGrantStatus(grantStatus, fallback string) string {
	switch grantStatus {
	case "":
		return fallback
	case service.GachaGrantStatusRevoked:
		return "revoked"
	default:
		return "granted"
	}
}

func (r *gachaRepository) DismissIntro(ctx context.Context, userID int64) error {
	_, err := r.client.ExecContext(ctx, `
INSERT INTO gacha_user_state (user_id, intro_dismissed_at, created_at, updated_at)
SELECT id, NOW(), NOW(), NOW() FROM users WHERE id = $1
ON CONFLICT (user_id) DO UPDATE
SET intro_dismissed_at = COALESCE(gacha_user_state.intro_dismissed_at, NOW()),
    updated_at = NOW()`, userID)
	if err != nil {
		return fmt.Errorf("dismiss gacha intro: %w", err)
	}
	return nil
}

// ---------- 发券 ----------

func insertGachaGrantTx(ctx context.Context, q affiliateQueryExecer, in service.GachaGrantInput, quantity int) (bool, error) {
	var id int64
	err := gachaScanRow(ctx, q, `
INSERT INTO gacha_ticket_grants (user_id, source, source_ref, quantity, remaining, base_amount, status, reason, operator_id, expires_at, created_at, updated_at)
SELECT u.id, $2, $3, $4, $4, $5, 'active', $6, $7, $8, NOW(), NOW()
FROM users u
WHERE u.id = $1 AND u.deleted_at IS NULL
ON CONFLICT (source_ref) DO NOTHING
RETURNING id`, []any{in.UserID, in.Source, in.SourceRef, quantity, in.BaseAmount, truncateGachaText(in.Reason, 255), nullableInt64Arg(in.OperatorID), in.ExpiresAt}, &id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("insert gacha grant: %w", err)
	}
	return true, nil
}

func truncateGachaText(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > max {
		return string(r[:max])
	}
	return string(r)
}

func (r *gachaRepository) GrantTopUpTickets(ctx context.Context, in service.GachaGrantInput, monthStart time.Time, monthCap int) (int, error) {
	granted := 0
	err := r.withTx(ctx, func(txCtx context.Context, q affiliateQueryExecer) error {
		if err := lockGachaUserTx(txCtx, q, in.UserID); err != nil {
			return err
		}
		var exists int
		if err := gachaScanRow(txCtx, q, `SELECT COUNT(*) FROM gacha_ticket_grants WHERE source_ref = $1`, []any{in.SourceRef}, &exists); err != nil {
			return err
		}
		if exists > 0 {
			return nil
		}
		quantity := in.Quantity
		if monthCap > 0 {
			var used int
			if err := gachaScanRow(txCtx, q, `
SELECT COALESCE(SUM(quantity), 0)
FROM gacha_ticket_grants
WHERE user_id = $1 AND source IN ($2, $3) AND created_at >= $4`,
				[]any{in.UserID, service.GachaSourceRecharge, service.GachaSourceAdminTopUp, monthStart}, &used); err != nil {
				return err
			}
			if left := monthCap - used; quantity > left {
				quantity = left
			}
		}
		if quantity <= 0 {
			return nil
		}
		ok, err := insertGachaGrantTx(txCtx, q, in, quantity)
		if err != nil {
			return err
		}
		if ok {
			granted = quantity
		}
		return nil
	})
	return granted, err
}

// gachaInviteSameNetworkLimit 同 IP / 同网段 24 小时内最多送几次好友注册券，和体验金的限额一致。
const gachaInviteSameNetworkLimit = 2

func (r *gachaRepository) GrantInviteTicket(ctx context.Context, inviterID, inviteeID int64, quantity int, expiresAt, dayStart time.Time, dailyCap int) (bool, error) {
	if quantity <= 0 {
		return false, nil
	}
	granted := false
	err := r.withTx(ctx, func(txCtx context.Context, q affiliateQueryExecer) error {
		if err := lockGachaUserTx(txCtx, q, inviterID); err != nil {
			return err
		}
		var boundInviter sql.NullInt64
		var sameIP bool
		var regIP, regSubnet string
		err := gachaScanRow(txCtx, q, `SELECT inviter_id, COALESCE(same_ip_warning, false), COALESCE(register_ip, ''), COALESCE(register_ip_subnet, '') FROM user_affiliates WHERE user_id = $1`, []any{inviteeID}, &boundInviter, &sameIP, &regIP, &regSubnet)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if !boundInviter.Valid || boundInviter.Int64 != inviterID || sameIP {
			return nil
		}
		// 和体验金一样：同 IP / 同网段注册的新号，24 小时内最多给邀请人送 2 次注册券。
		// 单独算一遍，是因为体验金全站熔断时不再登记发放，那边的同网段计数会失效。
		if regIP != "" || regSubnet != "" {
			if err := lockGachaKeyTx(txCtx, q, "gacha_invite_ip"); err != nil {
				return err
			}
			var sameNet int
			if err := gachaScanRow(txCtx, q, `
SELECT COUNT(*)
FROM gacha_ticket_grants g
JOIN user_affiliates ua ON g.source_ref = 'invite:' || ua.user_id::text
WHERE g.source = $1
  AND g.created_at >= NOW() - INTERVAL '24 hours'
  AND ua.user_id <> $2
  AND (($3 <> '' AND ua.register_ip = $3) OR ($4 <> '' AND ua.register_ip_subnet = $4))`,
				[]any{service.GachaSourceInvite, inviteeID, regIP, regSubnet}, &sameNet); err != nil {
				return fmt.Errorf("count same network invite grants: %w", err)
			}
			if sameNet >= gachaInviteSameNetworkLimit {
				return nil
			}
		}
		if dailyCap > 0 {
			var today int
			if err := gachaScanRow(txCtx, q, `
SELECT COALESCE(SUM(quantity), 0)
FROM gacha_ticket_grants
WHERE user_id = $1 AND source = $2 AND created_at >= $3`, []any{inviterID, service.GachaSourceInvite, dayStart}, &today); err != nil {
				return err
			}
			if today >= dailyCap {
				return nil
			}
			if quantity > dailyCap-today {
				quantity = dailyCap - today
			}
		}
		ok, err := insertGachaGrantTx(txCtx, q, service.GachaGrantInput{
			UserID:    inviterID,
			Source:    service.GachaSourceInvite,
			SourceRef: fmt.Sprintf("invite:%d", inviteeID),
			Reason:    fmt.Sprintf("邀请新用户 #%d 注册", inviteeID),
			ExpiresAt: expiresAt,
		}, quantity)
		granted = ok
		return err
	})
	return granted, err
}

func (r *gachaRepository) GrantInvitePaidTickets(ctx context.Context, inviterID, inviteeID int64, quantity int, threshold float64, expiresAt time.Time) (bool, error) {
	if quantity <= 0 {
		return false, nil
	}
	granted := false
	err := r.withTx(ctx, func(txCtx context.Context, q affiliateQueryExecer) error {
		// 先锁好友的返利行、再锁邀请人：和退款事务（先改返利累计、再收回抽卡券）加锁顺序一致，
		// 退款没提交前这里会等着，读到的是退款后的累计实付，不会发出该被收回的券。
		var boundInviter sql.NullInt64
		var paid float64
		err := gachaScanRow(txCtx, q, `SELECT inviter_id, COALESCE(total_paid_amount, 0) FROM user_affiliates WHERE user_id = $1 FOR UPDATE`, []any{inviteeID}, &boundInviter, &paid)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := lockGachaUserTx(txCtx, q, inviterID); err != nil {
			return err
		}
		if !boundInviter.Valid || boundInviter.Int64 != inviterID || paid+1e-9 < threshold {
			return nil
		}
		ok, err := insertGachaGrantTx(txCtx, q, service.GachaGrantInput{
			UserID:     inviterID,
			Source:     service.GachaSourceInvitePaid,
			SourceRef:  fmt.Sprintf("invite_paid:%d", inviteeID),
			Reason:     fmt.Sprintf("好友 #%d 累计充值满 %s 元", inviteeID, strconv.FormatFloat(threshold, 'f', -1, 64)),
			BaseAmount: threshold,
			ExpiresAt:  expiresAt,
		}, quantity)
		granted = ok
		return err
	})
	return granted, err
}

func (r *gachaRepository) ClawbackInvitePaid(ctx context.Context, inviteeID, orderID int64, reason string) (*service.GachaClawbackResult, error) {
	var result *service.GachaClawbackResult
	err := r.withTx(ctx, func(txCtx context.Context, q affiliateQueryExecer) error {
		// 与发券方先锁同一好友行，等锁后再取原券快照，避免追溯应用新门槛。
		var paid, threshold float64
		err := gachaScanRow(txCtx, q, `SELECT COALESCE(total_paid_amount,0) FROM user_affiliates WHERE user_id=$1 FOR UPDATE`, []any{inviteeID}, &paid)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		ref := fmt.Sprintf("invite_paid:%d", inviteeID)
		err = gachaScanRow(txCtx, q, `SELECT base_amount FROM gacha_ticket_grants WHERE source_ref=$1 AND source='invite_paid'`, []any{ref}, &threshold)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if paid+1e-9 >= threshold {
			return nil
		}
		result, err = r.clawbackGrantBySourceRef(txCtx, ref, reason, orderID)
		return err
	})
	return result, err
}

func (r *gachaRepository) GrantTickets(ctx context.Context, in service.GachaGrantInput) (bool, error) {
	if in.Quantity <= 0 {
		return false, nil
	}
	return insertGachaGrantTx(ctx, r.client, in, in.Quantity)
}

func (r *gachaRepository) ResolveUserEmails(ctx context.Context, emails []string) (map[string]int64, error) {
	out := make(map[string]int64, len(emails))
	if len(emails) == 0 {
		return out, nil
	}
	rows, err := r.client.QueryContext(ctx, `
SELECT id, LOWER(email)
FROM users
WHERE deleted_at IS NULL AND LOWER(email) = ANY($1)`, pq.Array(emails))
	if err != nil {
		return nil, fmt.Errorf("resolve gacha user emails: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var email string
		if err := rows.Scan(&id, &email); err != nil {
			return nil, err
		}
		out[email] = id
	}
	return out, rows.Err()
}

const gachaGrantColumns = `g.id, g.user_id, COALESCE(u.email, ''), g.source, g.source_ref, g.quantity, g.remaining, g.base_amount, g.status,
       g.reason, g.operator_id, g.expires_at, g.revoked_at, g.revoke_reason, g.created_at`

func scanGachaGrants(rows *sql.Rows) ([]service.GachaTicketGrant, error) {
	defer func() { _ = rows.Close() }()
	out := []service.GachaTicketGrant{}
	for rows.Next() {
		var g service.GachaTicketGrant
		var operatorID sql.NullInt64
		var revokedAt sql.NullTime
		if err := rows.Scan(&g.ID, &g.UserID, &g.UserEmail, &g.Source, &g.SourceRef, &g.Quantity, &g.Remaining, &g.BaseAmount, &g.Status,
			&g.Reason, &operatorID, &g.ExpiresAt, &revokedAt, &g.RevokeReason, &g.CreatedAt); err != nil {
			return nil, err
		}
		if operatorID.Valid {
			v := operatorID.Int64
			g.OperatorID = &v
		}
		if revokedAt.Valid {
			v := revokedAt.Time
			g.RevokedAt = &v
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (r *gachaRepository) RevokeGrant(ctx context.Context, grantID int64, reason string) (*service.GachaTicketGrant, error) {
	var userID int64
	if err := gachaScanRow(ctx, r.client, `SELECT user_id FROM gacha_ticket_grants WHERE id = $1`, []any{grantID}, &userID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, infraerrors.NotFound("GACHA_GRANT_NOT_FOUND", "发券记录不存在")
		}
		return nil, err
	}
	var out *service.GachaTicketGrant
	err := r.withTx(ctx, func(txCtx context.Context, q affiliateQueryExecer) error {
		if err := lockGachaUserTx(txCtx, q, userID); err != nil {
			return err
		}
		res, err := q.ExecContext(txCtx, `
UPDATE gacha_ticket_grants
SET status = 'revoked', remaining = 0, revoked_at = NOW(), revoke_reason = $2, updated_at = NOW()
WHERE id = $1 AND status = 'active'`, grantID, truncateGachaText(reason, 255))
		if err != nil {
			return fmt.Errorf("revoke gacha grant: %w", err)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return infraerrors.Conflict("GACHA_GRANT_NOT_ACTIVE", "这笔券已经作废过了")
		}
		rows, err := q.QueryContext(txCtx, `SELECT `+gachaGrantColumns+` FROM gacha_ticket_grants g LEFT JOIN users u ON u.id = g.user_id WHERE g.id = $1`, grantID)
		if err != nil {
			return err
		}
		items, err := scanGachaGrants(rows)
		if err != nil {
			return err
		}
		if len(items) > 0 {
			out = &items[0]
		}
		return nil
	})
	return out, err
}

func (r *gachaRepository) ClawbackRedeemCode(ctx context.Context, rechargeCode, reason string, orderID int64) (*service.GachaClawbackResult, error) {
	if strings.TrimSpace(rechargeCode) == "" {
		return nil, nil
	}
	return r.clawbackGrantBySourceRef(ctx, service.GachaRedeemSourceRef(rechargeCode), reason, orderID)
}

// clawbackGrantBySourceRef 作废一笔发券（还没作废的话），并收回用这笔券抽到的奖励：
// 抽卡记录标记作废、待发货的 UR 券作废、从余额里全额扣回（可为负数）。重复调用安全。
func (r *gachaRepository) clawbackGrantBySourceRef(ctx context.Context, sourceRef, reason string, orderID int64) (*service.GachaClawbackResult, error) {
	var userID int64
	if err := gachaScanRow(ctx, clientFromContext(ctx, r.client), `SELECT user_id FROM gacha_ticket_grants WHERE source_ref = $1`, []any{sourceRef}, &userID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}

	result := &service.GachaClawbackResult{UserID: userID}
	err := r.withTx(ctx, func(txCtx context.Context, q affiliateQueryExecer) error {
		if err := lockGachaBalanceTx(txCtx, q, userID); err != nil {
			return err
		}
		var grantID int64
		var status string
		var remaining int
		if err := gachaScanRow(txCtx, q, `SELECT id, status, remaining FROM gacha_ticket_grants WHERE source_ref = $1 FOR UPDATE`, []any{sourceRef}, &grantID, &status, &remaining); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		result.GrantIDs = []int64{grantID}
		if status == service.GachaGrantStatusActive {
			if _, err := q.ExecContext(txCtx, `
UPDATE gacha_ticket_grants
SET status = 'revoked', remaining = 0, revoked_at = NOW(), revoke_reason = $2, updated_at = NOW()
WHERE id = $1`, grantID, truncateGachaText(reason, 255)); err != nil {
				return fmt.Errorf("revoke refunded grant: %w", err)
			}
			result.TicketsRevoked = remaining
		}

		rows, err := q.QueryContext(txCtx, `
UPDATE gacha_draws
SET status = 'revoked', revoked_at = NOW()
WHERE grant_id = $1 AND status = 'granted'
RETURNING id, reward_amount`, grantID)
		if err != nil {
			return fmt.Errorf("revoke refunded draws: %w", err)
		}
		var drawIDs []int64
		for rows.Next() {
			var id int64
			var reward float64
			if err := rows.Scan(&id, &reward); err != nil {
				_ = rows.Close()
				return err
			}
			drawIDs = append(drawIDs, id)
			result.RewardRevoked += reward
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		result.DrawsRevoked = len(drawIDs)

		if len(drawIDs) > 0 {
			res, err := q.ExecContext(txCtx, `
UPDATE gacha_ur_vouchers
SET status = 'revoked',
    note = CASE WHEN note = '' THEN $2 ELSE note || '；' || $2 END,
    updated_at = NOW()
WHERE draw_id = ANY($1) AND status = 'pending'`, pq.Array(drawIDs), truncateGachaText(reason, 255))
			if err != nil {
				return fmt.Errorf("revoke refunded vouchers: %w", err)
			}
			n, _ := res.RowsAffected()
			result.VouchersRevoked = int(n)

			// 实物已交付的券继续占用库存。draw_id → grant_id 保留原 source_ref。
			pending, err := q.QueryContext(txCtx, `
UPDATE gacha_ur_vouchers
SET recovery_requested_at = NOW(), recovery_order_id = $2, updated_at = NOW()
WHERE draw_id = ANY($1) AND status = 'delivered' AND recovery_requested_at IS NULL
RETURNING id`, pq.Array(drawIDs), orderID)
			if err != nil {
				return fmt.Errorf("flag delivered vouchers for recovery: %w", err)
			}
			defer func() { _ = pending.Close() }()
			for pending.Next() {
				var id int64
				if err := pending.Scan(&id); err != nil {
					return err
				}
				result.RecoveryVoucherIDs = append(result.RecoveryVoucherIDs, id)
			}
			if err := pending.Err(); err != nil {
				return err
			}

			// 用户锁内按实际抽取顺序重算，保留混合来源十连和后续保底的有效部分。
			if _, err := q.ExecContext(txCtx, `
UPDATE gacha_user_state SET pity_count = (
    SELECT COUNT(*) FROM gacha_draws
    WHERE user_id = $1 AND status = 'granted' AND id > COALESCE((
        SELECT MAX(id) FROM gacha_draws
        WHERE user_id = $1 AND status = 'granted' AND rarity IN ('SSR', 'UR')
    ), 0)
), updated_at = NOW() WHERE user_id = $1`, userID); err != nil {
				return fmt.Errorf("recompute gacha pity: %w", err)
			}
		}

		// 全额扣回，余额不够就扣成负数，和返利退款收回的做法一致，下次充值先抵扣
		if result.RewardRevoked > 0 {
			if _, err := q.ExecContext(txCtx, `UPDATE users SET balance = balance - $1, updated_at = NOW() WHERE id = $2`, result.RewardRevoked, userID); err != nil {
				return fmt.Errorf("deduct refunded gacha reward: %w", err)
			}
			result.BalanceDeducted = result.RewardRevoked
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ---------- 后台查询 ----------

type gachaWhere struct {
	clauses []string
	args    []any
}

func (w *gachaWhere) add(clause string, arg any) {
	w.args = append(w.args, arg)
	w.clauses = append(w.clauses, strings.ReplaceAll(clause, "?", fmt.Sprintf("$%d", len(w.args))))
}

func (w *gachaWhere) sql() string {
	if len(w.clauses) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(w.clauses, " AND ")
}

func (w *gachaWhere) page(page, pageSize int) (string, []any) {
	args := append([]any{}, w.args...)
	args = append(args, pageSize, (page-1)*pageSize)
	return fmt.Sprintf(" LIMIT $%d OFFSET $%d", len(args)-1, len(args)), args
}

func (r *gachaRepository) countRows(ctx context.Context, query string, args []any) (int64, error) {
	var total int64
	if err := gachaScanRow(ctx, r.client, query, args, &total); err != nil {
		return 0, err
	}
	return total, nil
}

func (r *gachaRepository) ListDraws(ctx context.Context, f service.GachaAdminFilter) ([]service.GachaDrawRecord, int64, error) {
	w := &gachaWhere{}
	if f.UserID > 0 {
		w.add("d.user_id = ?", f.UserID)
	}
	if f.Pool != "" {
		w.add("d.pool = ?", f.Pool)
	}
	if f.Rarity != "" {
		w.add("d.rarity = ?", f.Rarity)
	}
	if f.Status != "" {
		w.add("d.status = ?", f.Status)
	}
	total, err := r.countRows(ctx, `SELECT COUNT(*) FROM gacha_draws d`+w.sql(), w.args)
	if err != nil {
		return nil, 0, fmt.Errorf("count gacha draws: %w", err)
	}
	limit, args := w.page(f.Page, f.PageSize)
	rows, err := r.client.QueryContext(ctx, `SELECT `+gachaDrawColumns+gachaDrawFrom+w.sql()+` ORDER BY d.created_at DESC, d.id DESC`+limit, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list gacha draws: %w", err)
	}
	items, err := scanGachaDraws(rows)
	return items, total, err
}

func (r *gachaRepository) ListGrants(ctx context.Context, f service.GachaAdminFilter) ([]service.GachaTicketGrant, int64, error) {
	w := &gachaWhere{}
	if f.UserID > 0 {
		w.add("g.user_id = ?", f.UserID)
	}
	if f.Source != "" {
		w.add("g.source = ?", f.Source)
	}
	if f.Status != "" {
		w.add("g.status = ?", f.Status)
	}
	total, err := r.countRows(ctx, `SELECT COUNT(*) FROM gacha_ticket_grants g`+w.sql(), w.args)
	if err != nil {
		return nil, 0, fmt.Errorf("count gacha grants: %w", err)
	}
	limit, args := w.page(f.Page, f.PageSize)
	rows, err := r.client.QueryContext(ctx, `SELECT `+gachaGrantColumns+` FROM gacha_ticket_grants g LEFT JOIN users u ON u.id = g.user_id`+w.sql()+` ORDER BY g.created_at DESC, g.id DESC`+limit, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list gacha grants: %w", err)
	}
	items, err := scanGachaGrants(rows)
	return items, total, err
}

const gachaVoucherColumns = `v.id, v.user_id, COALESCE(u.email, ''), v.draw_id, v.status, v.issue_month, v.note, v.delivered_at, v.delivered_by, v.created_at, v.recovery_requested_at, v.recovery_order_id, v.recovered_at, v.recovered_by`

func scanGachaVouchers(rows *sql.Rows) ([]service.GachaURVoucher, error) {
	defer func() { _ = rows.Close() }()
	out := []service.GachaURVoucher{}
	for rows.Next() {
		var v service.GachaURVoucher
		if err := rows.Scan(&v.ID, &v.UserID, &v.UserEmail, &v.DrawID, &v.Status, &v.IssueMonth,
			&v.Note, &v.DeliveredAt, &v.DeliveredBy, &v.CreatedAt,
			&v.RecoveryRequestedAt, &v.RecoveryOrderID, &v.RecoveredAt, &v.RecoveredBy); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (r *gachaRepository) ListURVouchers(ctx context.Context, f service.GachaAdminFilter) ([]service.GachaURVoucher, int64, error) {
	w := &gachaWhere{}
	if f.UserID > 0 {
		w.add("v.user_id = ?", f.UserID)
	}
	const openRecovery = "(v.status = 'delivered' AND v.recovery_requested_at IS NOT NULL AND v.recovered_at IS NULL)"
	switch f.Status {
	case "recovery":
		w.clauses = append(w.clauses, openRecovery)
	case "actionable":
		w.clauses = append(w.clauses, "(v.status = 'pending' OR "+openRecovery+")")
	case "":
	default:
		w.add("v.status = ?", f.Status)
	}
	total, err := r.countRows(ctx, `SELECT COUNT(*) FROM gacha_ur_vouchers v`+w.sql(), w.args)
	if err != nil {
		return nil, 0, fmt.Errorf("count ur vouchers: %w", err)
	}
	limit, args := w.page(f.Page, f.PageSize)
	rows, err := r.client.QueryContext(ctx, `SELECT `+gachaVoucherColumns+` FROM gacha_ur_vouchers v LEFT JOIN users u ON u.id = v.user_id`+w.sql()+` ORDER BY v.created_at DESC, v.id DESC`+limit, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list ur vouchers: %w", err)
	}
	items, err := scanGachaVouchers(rows)
	return items, total, err
}

func (r *gachaRepository) UpdateURVoucher(ctx context.Context, id int64, status, note string, operatorID int64) (*service.GachaURVoucher, error) {
	var res sql.Result
	var err error
	if status == service.GachaVoucherRecovered {
		res, err = r.client.ExecContext(ctx, `
UPDATE gacha_ur_vouchers SET recovered_at=NOW(), recovered_by=$2, updated_at=NOW()
WHERE id=$1 AND status='delivered' AND recovery_requested_at IS NOT NULL AND recovered_at IS NULL`, id, operatorID)
	} else {
		res, err = r.client.ExecContext(ctx, `
UPDATE gacha_ur_vouchers
SET status = $2::varchar,
    note = CASE WHEN $3::text = '' THEN note ELSE $3::text END,
    delivered_at = CASE WHEN $2::varchar = 'delivered' THEN NOW() ELSE delivered_at END,
    delivered_by = CASE WHEN $2::varchar = 'delivered' THEN $4::bigint ELSE delivered_by END,
    updated_at = NOW()
WHERE id = $1 AND status = 'pending'`, id, status, note, nullableInt64Arg(operatorIDPtr(operatorID)))
	}
	if err != nil {
		return nil, fmt.Errorf("update ur voucher: %w", err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		var exists int
		if err := gachaScanRow(ctx, r.client, `SELECT COUNT(*) FROM gacha_ur_vouchers WHERE id = $1`, []any{id}, &exists); err == nil && exists == 0 {
			return nil, infraerrors.NotFound("GACHA_VOUCHER_NOT_FOUND", "兑换券不存在")
		}
		if status == service.GachaVoucherRecovered {
			return nil, infraerrors.Conflict("GACHA_VOUCHER_NOT_RECOVERABLE", "没有待确认的回收任务")
		}
		return nil, infraerrors.Conflict("GACHA_VOUCHER_NOT_PENDING", "只能处理待交付的兑换券")
	}
	rows, err := r.client.QueryContext(ctx, `SELECT `+gachaVoucherColumns+` FROM gacha_ur_vouchers v LEFT JOIN users u ON u.id = v.user_id WHERE v.id = $1`, id)
	if err != nil {
		return nil, err
	}
	items, err := scanGachaVouchers(rows)
	if err != nil || len(items) == 0 {
		return nil, err
	}
	return &items[0], nil
}

func operatorIDPtr(id int64) *int64 {
	if id <= 0 {
		return nil
	}
	return &id
}

func (r *gachaRepository) ListLaunchCandidates(ctx context.Context, threshold float64) ([]service.GachaLaunchCandidate, error) {
	rows, err := r.client.QueryContext(ctx, `
WITH inflow AS (
    SELECT used_by AS user_id,
           SUM(value) AS total,
           COALESCE(SUM(value) FILTER (WHERE type = $2), 0) AS admin_total
    FROM redeem_codes
    WHERE status = 'used' AND type IN ($1, $2) AND value > 0 AND used_by IS NOT NULL
    GROUP BY used_by
), refunds AS (
    -- 只扣余额充值订单里已经退成功的金额（订阅订单、退款中、退款失败都不算）
    SELECT po.user_id, SUM(po.refund_amount) AS refunded
    FROM payment_orders po
    JOIN redeem_codes rc ON rc.code = po.recharge_code AND rc.type = $1
    WHERE po.refund_amount > 0
      AND po.status IN ('`+payment.OrderStatusRefunded+`', '`+payment.OrderStatusPartiallyRefunded+`')
    GROUP BY po.user_id
)
SELECT u.id,
       COALESCE(u.email, ''),
       i.total - COALESCE(rf.refunded, 0) AS net,
       i.admin_total,
       EXISTS (SELECT 1 FROM gacha_ticket_grants g WHERE g.source_ref = 'launch:' || u.id::text)
FROM inflow i
JOIN users u ON u.id = i.user_id AND u.deleted_at IS NULL
LEFT JOIN refunds rf ON rf.user_id = i.user_id
WHERE i.total - COALESCE(rf.refunded, 0) >= $3
ORDER BY net DESC`, service.RedeemTypeBalance, service.AdjustmentTypeAdminBalance, threshold)
	if err != nil {
		return nil, fmt.Errorf("list launch candidates: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []service.GachaLaunchCandidate{}
	for rows.Next() {
		var c service.GachaLaunchCandidate
		if err := rows.Scan(&c.UserID, &c.Email, &c.NetInflow, &c.AdminInflow, &c.AlreadyGiven); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *gachaRepository) Overview(ctx context.Context, now, dayStart, monthStart time.Time) (*service.GachaOverview, error) {
	day := dayStart.Format("2006-01-02")
	month := monthStart.Format("2006-01")
	ov := &service.GachaOverview{
		MonthTicketsGranted: map[string]int{},
		MonthRewardByPool:   map[string]float64{},
	}
	if err := gachaScanRow(ctx, r.client, `
SELECT COUNT(*) FILTER (WHERE pool = 'free'),
       COALESCE(SUM(reward_amount) FILTER (WHERE pool = 'free'), 0),
       COUNT(*) FILTER (WHERE pool <> 'free'),
       COALESCE(SUM(reward_amount) FILTER (WHERE pool <> 'free'), 0)
FROM gacha_draws
WHERE draw_day = $1::date`, []any{day}, &ov.TodayFreeDraws, &ov.TodayFreeReward, &ov.TodayTicketDraws, &ov.TodayTicketReward); err != nil {
		return nil, fmt.Errorf("overview today: %w", err)
	}

	rows, err := r.client.QueryContext(ctx, `SELECT source, COALESCE(SUM(quantity), 0) FROM gacha_ticket_grants WHERE created_at >= $1 GROUP BY source`, monthStart)
	if err != nil {
		return nil, fmt.Errorf("overview grants: %w", err)
	}
	for rows.Next() {
		var source string
		var qty int
		if err := rows.Scan(&source, &qty); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ov.MonthTicketsGranted[source] = qty
	}
	_ = rows.Close()

	rows, err = r.client.QueryContext(ctx, `
SELECT pool,
       COALESCE(SUM(reward_amount) FILTER (WHERE status = 'granted'), 0),
       COALESCE(SUM(reward_amount) FILTER (WHERE status = 'revoked'), 0),
       COUNT(*) FILTER (WHERE grant_id IS NOT NULL)
FROM gacha_draws
WHERE created_at >= $1
GROUP BY pool`, monthStart)
	if err != nil {
		return nil, fmt.Errorf("overview rewards: %w", err)
	}
	for rows.Next() {
		var pool string
		var granted, revoked float64
		var used int
		if err := rows.Scan(&pool, &granted, &revoked, &used); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ov.MonthRewardByPool[pool] = granted
		ov.MonthRewardRevoked += revoked
		ov.MonthTicketsUsed += used
	}
	_ = rows.Close()

	if err := gachaScanRow(ctx, r.client, `
SELECT COUNT(*) FILTER (WHERE issue_month = $1 AND status <> 'revoked'),
       COUNT(*) FILTER (WHERE status = 'pending')
FROM gacha_ur_vouchers`, []any{month}, &ov.MonthURIssued, &ov.PendingURVouchers); err != nil {
		return nil, fmt.Errorf("overview vouchers: %w", err)
	}
	if err := gachaScanRow(ctx, r.client, `
SELECT COALESCE(SUM(remaining), 0)
FROM gacha_ticket_grants
WHERE status = 'active' AND remaining > 0 AND expires_at > $1`, []any{now}, &ov.OutstandingTickets); err != nil {
		return nil, fmt.Errorf("overview outstanding: %w", err)
	}
	return ov, nil
}
