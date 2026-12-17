-- 每日抽卡（矿石图鉴）
-- gacha_ticket_grants：每一次发券是一行（充值/后台加款/邀请/千元老客户/后台手动），remaining 记录剩余张数，按到期时间先后消耗。
-- gacha_draws：每抽出一张卡是一行（十连是同一 batch_id 下 10 行），同时是奖励额度的流水，退款回收时按 grant_id 找回。
-- gacha_user_state：保底计数、累计抽数、首页引导气泡是否已关闭。
-- gacha_ur_vouchers：UR（GPT Team 子号）兑换券，人工交付。

CREATE TABLE IF NOT EXISTS gacha_ticket_grants (
    id            BIGSERIAL PRIMARY KEY,
    user_id       BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    source        VARCHAR(24) NOT NULL,
    source_ref    VARCHAR(96) NOT NULL,
    quantity      INT NOT NULL,
    remaining     INT NOT NULL,
    base_amount   DECIMAL(20,8) NOT NULL DEFAULT 0,
    status        VARCHAR(16) NOT NULL DEFAULT 'active',
    reason        VARCHAR(255) NOT NULL DEFAULT '',
    operator_id   BIGINT NULL,
    expires_at    TIMESTAMPTZ NOT NULL,
    revoked_at    TIMESTAMPTZ NULL,
    revoke_reason VARCHAR(255) NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT gacha_ticket_grants_quantity_positive CHECK (quantity > 0),
    CONSTRAINT gacha_ticket_grants_remaining_range CHECK (remaining >= 0 AND remaining <= quantity)
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_gacha_ticket_grants_source_ref
    ON gacha_ticket_grants (source_ref);
CREATE INDEX IF NOT EXISTS idx_gacha_ticket_grants_user_active
    ON gacha_ticket_grants (user_id, expires_at, id)
    WHERE status = 'active' AND remaining > 0;
CREATE INDEX IF NOT EXISTS idx_gacha_ticket_grants_user_created
    ON gacha_ticket_grants (user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_gacha_ticket_grants_created
    ON gacha_ticket_grants (created_at);

CREATE TABLE IF NOT EXISTS gacha_draws (
    id             BIGSERIAL PRIMARY KEY,
    user_id        BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    batch_id       VARCHAR(40) NOT NULL,
    pool           VARCHAR(16) NOT NULL,
    slot           SMALLINT NOT NULL DEFAULT 1,
    grant_id       BIGINT NULL REFERENCES gacha_ticket_grants(id) ON DELETE SET NULL,
    card_id        SMALLINT NOT NULL,
    rarity         VARCHAR(8) NOT NULL,
    reward_amount  DECIMAL(20,8) NOT NULL DEFAULT 0,
    pity_triggered BOOLEAN NOT NULL DEFAULT false,
    ur_converted   BOOLEAN NOT NULL DEFAULT false,
    status         VARCHAR(16) NOT NULL DEFAULT 'granted',
    draw_day       DATE NOT NULL,
    revoked_at     TIMESTAMPTZ NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 每人每天只有一次免费抽，靠唯一索引兜底并发
CREATE UNIQUE INDEX IF NOT EXISTS uq_gacha_draws_free_daily
    ON gacha_draws (user_id, draw_day)
    WHERE pool = 'free';
CREATE INDEX IF NOT EXISTS idx_gacha_draws_user_created
    ON gacha_draws (user_id, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_gacha_draws_day_pool
    ON gacha_draws (draw_day, pool);
CREATE INDEX IF NOT EXISTS idx_gacha_draws_grant
    ON gacha_draws (grant_id)
    WHERE grant_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_gacha_draws_created
    ON gacha_draws (created_at);

CREATE TABLE IF NOT EXISTS gacha_user_state (
    user_id            BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    pity_count         INT NOT NULL DEFAULT 0,
    total_draws        INT NOT NULL DEFAULT 0,
    intro_dismissed_at TIMESTAMPTZ NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS gacha_ur_vouchers (
    id           BIGSERIAL PRIMARY KEY,
    user_id      BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    draw_id      BIGINT NOT NULL REFERENCES gacha_draws(id) ON DELETE CASCADE,
    status       VARCHAR(16) NOT NULL DEFAULT 'pending',
    issue_month  CHAR(7) NOT NULL,
    note         TEXT NOT NULL DEFAULT '',
    delivered_at TIMESTAMPTZ NULL,
    delivered_by BIGINT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 退款时已交付的券保留 delivered 与发放月份，回收待办和确认独立留痕。
ALTER TABLE gacha_ur_vouchers
    ADD COLUMN IF NOT EXISTS recovery_order_id BIGINT,
    ADD COLUMN IF NOT EXISTS recovery_requested_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS recovered_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS recovered_by BIGINT;
CREATE UNIQUE INDEX IF NOT EXISTS uq_gacha_ur_vouchers_draw
    ON gacha_ur_vouchers (draw_id);
CREATE INDEX IF NOT EXISTS idx_gacha_ur_vouchers_month
    ON gacha_ur_vouchers (issue_month);
CREATE INDEX IF NOT EXISTS idx_gacha_ur_vouchers_status
    ON gacha_ur_vouchers (status, created_at DESC);

COMMENT ON TABLE gacha_ticket_grants IS '每日抽卡：抽卡券发放记录（一次发放一行）';
COMMENT ON COLUMN gacha_ticket_grants.source IS 'recharge / admin_topup / invite / invite_paid / launch / admin_manual';
COMMENT ON COLUMN gacha_ticket_grants.source_ref IS '发放来源的幂等键，如 redeem:123、invite:456、invite_paid:456、launch:789';
COMMENT ON TABLE gacha_draws IS '每日抽卡：抽卡结果与奖励额度流水（一张卡一行）';
COMMENT ON COLUMN gacha_draws.pool IS 'free / single / ten';
COMMENT ON COLUMN gacha_draws.card_id IS '矿石图鉴编号 1-51，051 为 UR 无限宝石';
COMMENT ON TABLE gacha_user_state IS '每日抽卡：保底计数与引导状态';
COMMENT ON TABLE gacha_ur_vouchers IS '每日抽卡：UR（GPT Team 子号）兑换券，人工交付';
