package repository

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const contentModerationFlaggedHashSetKey = "content_moderation:flagged_hashes"

var refusalBurstIncrScript = redis.NewScript(`
local current = redis.call("INCR", KEYS[1])
if current == 1 then
	redis.call("PEXPIRE", KEYS[1], ARGV[1])
end
return current
`)

var refusalBurstAndCooldownScript = redis.NewScript(`
local current = redis.call("INCR", KEYS[1])
if current == 1 then
	redis.call("PEXPIRE", KEYS[1], ARGV[1])
end
local triggered = 0
if current >= tonumber(ARGV[2]) then
	redis.call("SET", KEYS[2], ARGV[3], "PX", ARGV[4])
	triggered = 1
end
return {current, triggered}
`)

type contentModerationHashCache struct {
	rdb *redis.Client
}

func NewContentModerationHashCache(rdb *redis.Client) service.ContentModerationHashCache {
	return &contentModerationHashCache{rdb: rdb}
}

func (c *contentModerationHashCache) RecordFlaggedInputHash(ctx context.Context, inputHash string) error {
	inputHash = strings.TrimSpace(inputHash)
	if c == nil || c.rdb == nil || inputHash == "" {
		return nil
	}
	return c.rdb.SAdd(ctx, contentModerationFlaggedHashSetKey, inputHash).Err()
}

func (c *contentModerationHashCache) HasFlaggedInputHash(ctx context.Context, inputHash string) (bool, error) {
	inputHash = strings.TrimSpace(inputHash)
	if c == nil || c.rdb == nil || inputHash == "" {
		return false, nil
	}
	return c.rdb.SIsMember(ctx, contentModerationFlaggedHashSetKey, inputHash).Result()
}

func (c *contentModerationHashCache) DeleteFlaggedInputHash(ctx context.Context, inputHash string) (bool, error) {
	inputHash = strings.TrimSpace(inputHash)
	if c == nil || c.rdb == nil || inputHash == "" {
		return false, nil
	}
	deleted, err := c.rdb.SRem(ctx, contentModerationFlaggedHashSetKey, inputHash).Result()
	if err != nil {
		return false, err
	}
	return deleted > 0, nil
}

func (c *contentModerationHashCache) ClearFlaggedInputHashes(ctx context.Context) (int64, error) {
	if c == nil || c.rdb == nil {
		return 0, nil
	}
	deleted, err := c.rdb.SCard(ctx, contentModerationFlaggedHashSetKey).Result()
	if err != nil {
		return 0, err
	}
	if deleted == 0 {
		return 0, nil
	}
	if err := c.rdb.Del(ctx, contentModerationFlaggedHashSetKey).Err(); err != nil {
		return 0, err
	}
	return deleted, nil
}

func (c *contentModerationHashCache) CountFlaggedInputHashes(ctx context.Context) (int64, error) {
	if c == nil || c.rdb == nil {
		return 0, nil
	}
	return c.rdb.SCard(ctx, contentModerationFlaggedHashSetKey).Result()
}

func (c *contentModerationHashCache) SetRefusalLock(ctx context.Context, key string, value string, ttl time.Duration) error {
	key = strings.TrimSpace(key)
	if c == nil || c.rdb == nil || key == "" || ttl <= 0 {
		return nil
	}
	return c.rdb.Set(ctx, key, value, ttl).Err()
}

func (c *contentModerationHashCache) GetRefusalLock(ctx context.Context, key string) (string, bool, error) {
	key = strings.TrimSpace(key)
	if c == nil || c.rdb == nil || key == "" {
		return "", false, nil
	}
	val, err := c.rdb.Get(ctx, key).Result()
	if errors.Is(err, redis.Nil) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return val, true, nil
}

func (c *contentModerationHashCache) IncrRefusalBurstWindow(ctx context.Context, key string, window time.Duration) (int64, error) {
	key = strings.TrimSpace(key)
	if c == nil || c.rdb == nil || key == "" || window <= 0 {
		return 0, nil
	}
	ms := window.Milliseconds()
	if ms <= 0 {
		ms = 1
	}
	return refusalBurstIncrScript.Run(ctx, c.rdb, []string{key}, ms).Int64()
}

func (c *contentModerationHashCache) MGetRefusalLocks(ctx context.Context, keys []string) (map[string]string, error) {
	if c == nil || c.rdb == nil || len(keys) == 0 {
		return nil, nil
	}
	vals, err := c.rdb.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(keys))
	for i, v := range vals {
		if v == nil {
			continue
		}
		if s, ok := v.(string); ok {
			out[keys[i]] = s
		}
	}
	return out, nil
}

func (c *contentModerationHashCache) IncrRefusalBurstAndCooldown(
	ctx context.Context,
	burstKey string,
	window time.Duration,
	threshold int64,
	cooldownKey string,
	cooldownVal string,
	cooldownTTL time.Duration,
) (int64, bool, error) {
	burstKey = strings.TrimSpace(burstKey)
	cooldownKey = strings.TrimSpace(cooldownKey)
	if c == nil || c.rdb == nil || burstKey == "" || cooldownKey == "" || window <= 0 || cooldownTTL <= 0 {
		return 0, false, nil
	}
	winMS := window.Milliseconds()
	if winMS <= 0 {
		winMS = 1
	}
	cdMS := cooldownTTL.Milliseconds()
	if cdMS <= 0 {
		cdMS = 1
	}
	res, err := refusalBurstAndCooldownScript.Run(ctx, c.rdb, []string{burstKey, cooldownKey}, winMS, threshold, cooldownVal, cdMS).Slice()
	if err != nil {
		return 0, false, err
	}
	var count int64
	var triggered bool
	if len(res) >= 1 {
		if n, ok := res[0].(int64); ok {
			count = n
		}
	}
	if len(res) >= 2 {
		if n, ok := res[1].(int64); ok {
			triggered = n == 1
		}
	}
	return count, triggered, nil
}
