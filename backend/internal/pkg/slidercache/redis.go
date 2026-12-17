// Package slidercache stores short-lived captcha state shared by API nodes.
package slidercache

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

type Store struct{ client *redis.Client }

func New(client *redis.Client) *Store {
	if client == nil {
		return nil
	}
	return &Store{client: client}
}

func (s *Store) Put(ctx context.Context, key, value string, ttl time.Duration) error {
	return s.client.Set(ctx, key, value, ttl).Err()
}

// Take returns an empty string for a missing, expired or already used entry.
func (s *Store) Take(ctx context.Context, key string) (string, error) {
	value, err := s.client.GetDel(ctx, key).Result()
	if errors.Is(err, redis.Nil) {
		return "", nil
	}
	return value, err
}

var sliderLimit = redis.NewScript(`
local n=redis.call("INCR",KEYS[1])
if n==1 then redis.call("EXPIRE",KEYS[1],60) end
return n`)

func (s *Store) CountRequest(ctx context.Context, key string) (int, error) {
	return sliderLimit.Run(ctx, s.client, []string{key}).Int()
}

// Keep only the latest three failures per dimension in a rolling 15-minute window.
// Redis time avoids clock skew between API nodes. Successful logins clear email only.
var sliderFailures = redis.NewScript(`
local t=redis.call('TIME')
local now=t[1]*1000000+t[2]
local required=0
for _,key in ipairs(KEYS) do
 redis.call('ZREMRANGEBYSCORE',key,'-inf',now-900000000)
 if ARGV[1]~='' then
  redis.call('ZADD',key,now,ARGV[1])
  redis.call('ZREMRANGEBYRANK',key,0,-4)
  redis.call('EXPIRE',key,900)
 end
 if redis.call('ZCARD',key)>=3 then required=1 end
end
return required`)

// A non-empty event records a failure before returning the new threshold state.
func (s *Store) LoginRequiresCaptcha(ctx context.Context, keys []string, event string) (bool, error) {
	required, err := sliderFailures.Run(ctx, s.client, keys, event).Int()
	return required != 0, err
}

func (s *Store) ClearEmail(ctx context.Context, key string) error {
	return s.client.Del(ctx, key).Err()
}
