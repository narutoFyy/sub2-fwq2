package repository

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/assistant"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const assistantPrefix = "assistant:{customer}:"

func (s *assistantStore) mac(values ...any) string {
	h := hmac.New(sha256.New, s.secret)
	_, _ = h.Write([]byte(assistantPrefix))
	_ = json.NewEncoder(h).Encode(values)
	return hex.EncodeToString(h.Sum(nil))
}
func (s *assistantStore) ready(a assistant.AuthSubject) bool {
	return a.Valid() && len(s.secret) > 0 && s.redis != nil
}
func (s *assistantStore) principals(a assistant.AuthSubject, ip string) (string, string, string) {
	day := timezone.Now().Format("20060102")
	if addr, e := netip.ParseAddr(ip); e == nil && addr.Unmap().Is6() {
		ip = netip.PrefixFrom(addr, 64).Masked().String()
	}
	return day, s.mac("user", a.UserID), s.mac("ip", day, ip)
}

var assistantRate = redis.NewScript(`
for i=1,2 do if tonumber(redis.call('get',KEYS[i]) or 0)>=tonumber(ARGV[i]) then return 0 end end
for i=1,2 do if redis.call('incr',KEYS[i])==1 then redis.call('expire',KEYS[i],60) end end
return 1`)

func (s *assistantStore) Allow(ctx context.Context, a assistant.AuthSubject, ip, kind string, perUser, perIP int) error {
	if !s.ready(a) {
		return assistant.ErrUnavailable
	}
	_, u, p := s.principals(a, ip)
	prefix := assistantPrefix + kind + ":"
	n, e := assistantRate.Run(ctx, s.redis, []string{prefix + u, prefix + p}, perUser, perIP).Int()
	if e != nil {
		return assistant.ErrUnavailable
	}
	if n != 1 {
		return assistant.ErrLimited
	}
	return nil
}
func (s *assistantStore) Remaining(ctx context.Context, a assistant.AuthSubject, paid bool) (int, error) {
	if !s.ready(a) {
		return 0, assistant.ErrUnavailable
	}
	day, u, _ := s.principals(a, "")
	n, e := s.redis.Get(ctx, assistantPrefix+day+":daily:"+u).Int()
	if e != nil && !errors.Is(e, redis.Nil) {
		return 0, assistant.ErrUnavailable
	}
	return max(0, assistant.Limits(paid).Daily-n), nil
}

// User, IP, unverified IP pool, daily turns, estimated microdollars,
// deduplication, leases and half-open probe all share a Redis Cluster slot.
var assistantReserve = redis.NewScript(`
local function num(i) return tonumber(redis.call('get',KEYS[i]) or 0) end
local function arg(i) return tonumber(ARGV[i]) end
local free=arg(3)==1
local now=tonumber(redis.call('time')[1])
redis.call('zremrangebyscore',KEYS[12],'-inf',now)
if num(1)>=arg(1) or num(2)>=arg(2) or num(3)>=20 or num(4)>=200 or
 (free and (num(5)>=6 or num(6)>=40 or num(9)+arg(6)>math.min(3000000,arg(5)))) or
 num(7)>=arg(4) or num(8)+arg(6)>arg(5) or redis.call('exists',KEYS[10],KEYS[11])>0 or
 redis.call('zcard',KEYS[12])>=8 then return 0 end
if redis.call('exists',KEYS[13])==1 then return -1 end
if redis.call('exists',KEYS[14])==1 and not redis.call('set',KEYS[15],ARGV[7],'NX','EX',45) then return -1 end
local function add(i,n,ttl)
 if redis.call('incrby',KEYS[i],n)==n then redis.call('expire',KEYS[i],ttl) end
end
add(1,1,60) add(2,1,172800) add(3,1,60) add(4,1,172800)
if free then add(5,1,60) add(6,1,172800) add(9,arg(6),172800) end
add(7,1,172800) add(8,arg(6),172800)
redis.call('set',KEYS[10],ARGV[7],'EX',172800)
redis.call('set',KEYS[11],ARGV[7],'EX',45)
redis.call('zadd',KEYS[12],now+45,ARGV[7])
redis.call('expire',KEYS[12],90)
if num(8)*5>=arg(5)*4 then return 1 end
return 2`)

func (s *assistantStore) Reserve(ctx context.Context, a assistant.AuthSubject, ip, turn string, paid bool, c assistant.Config) (assistant.Lease, error) {
	var l assistant.Lease
	if !s.ready(a) || !c.Valid() || !c.Enabled || !c.Inference || !assistant.ValidID(turn) {
		return l, assistant.ErrDisabled
	}
	day, u, p := s.principals(a, ip)
	d := assistantPrefix + day + ":"
	g := assistantPrefix
	t := assistant.Limits(paid)
	free := 0
	if !paid {
		free = 1
	}
	l = assistant.Lease{Owner: u + ":" + uuid.NewString(), Day: day, Paid: paid, Reserved: t.Reserve()}
	keys := []string{g + "min:" + u, d + "daily:" + u, g + "ip:" + p, d + "ip:" + p, g + "basic:" + p, d + "basic:" + p, d + "turns", d + "cost", d + "free", g + "turn:" + s.mac(u, turn), g + "busy:" + u, g + "pool", g + "open", g + "probe", g + "checking"}
	n, e := assistantReserve.Run(ctx, s.redis, keys, t.Minute, t.Daily, free, c.DailyTurns, int64(c.DailyUSD*1e6), l.Reserved, l.Owner).Int()
	if e != nil || n < 0 {
		return l, assistant.ErrUnavailable
	}
	if n == 0 {
		return l, assistant.ErrLimited
	}
	l.Explain = n == 2
	return l, nil
}

// Settle once, even after cancellation. A missing usage record costs the full
// reservation. Only -1 contributes a provider fault. -2 releases a probe without resetting prior failures.
var assistantSettle = redis.NewScript(`
if redis.call('zrem',KEYS[1],ARGV[1])==0 then return 0 end
if redis.call('get',KEYS[2])==ARGV[1] then redis.call('del',KEYS[2]) end
redis.call('incrby',KEYS[3],ARGV[2])
if ARGV[3]=='true' then redis.call('incrby',KEYS[4],ARGV[2]) end
local delay=tonumber(ARGV[4])
local probe=redis.call('get',KEYS[8])==ARGV[1]
if probe then redis.call('del',KEYS[8]) end
if delay==0 then
 redis.call('del',KEYS[5])
 if probe then redis.call('del',KEYS[7]) end
elseif delay==-1 then
 local t=redis.call('time')
 local now=t[1]*1000000+t[2]
 redis.call('zremrangebyscore',KEYS[5],'-inf',now-60000000)
 redis.call('zadd',KEYS[5],now,ARGV[1])
 redis.call('expire',KEYS[5],60)
 if probe or redis.call('zcard',KEYS[5])>=5 then delay=60 end
end
if delay>0 then
 delay=math.max(delay,redis.call('ttl',KEYS[6]))
 redis.call('set',KEYS[6],1,'EX',delay)
 redis.call('set',KEYS[7],1,'EX',delay+300)
end
return 1`)

func (s *assistantStore) Settle(ctx context.Context, l assistant.Lease, cost int64, backoff time.Duration) error {
	if len(l.Owner) < 65 {
		return assistant.ErrInvalid
	}
	if cost <= 0 {
		cost = l.Reserved
	}
	d := assistantPrefix + l.Day + ":"
	g := assistantPrefix
	return assistantSettle.Run(ctx, s.redis, []string{g + "pool", g + "busy:" + l.Owner[:64], d + "cost", d + "free", g + "faults", g + "open", g + "probe", g + "checking"}, l.Owner, cost-l.Reserved, strconv.FormatBool(!l.Paid), int64(backoff/time.Second)).Err()
}

func (s *assistantStore) Ref(ctx context.Context, a assistant.AuthSubject, id int64, snapshot string) (string, error) {
	if !s.ready(a) {
		return "", assistant.ErrInvalid
	}
	ref := uuid.NewString()
	return ref, s.redis.Set(ctx, assistantPrefix+"ref:"+s.mac(a, ref), fmt.Sprintf("%d %s", id, snapshot), 5*time.Minute).Err()
}
func (s *assistantStore) Resolve(ctx context.Context, a assistant.AuthSubject, ref string) (int64, string, error) {
	if !s.ready(a) || !assistant.ValidID(ref) {
		return 0, "", assistant.ErrInvalid
	}
	v, e := s.redis.Get(ctx, assistantPrefix+"ref:"+s.mac(a, ref)).Result()
	var id int64
	var hash string
	if e != nil {
		return 0, "", assistant.ErrStale
	}
	_, e = fmt.Sscan(v, &id, &hash)
	return id, hash, e
}
func (s *assistantStore) Issue(ctx context.Context, a assistant.AuthSubject, revision, kind string, payload any) (assistant.Ticket, error) {
	var t assistant.Ticket
	if !s.ready(a) {
		return t, assistant.ErrUnavailable
	}
	t = assistant.Ticket{ID: uuid.NewString(), Token: rand.Text(), Expires: time.Now().Add(120 * time.Second)}
	key := assistantPrefix + "ticket:" + s.mac(a, revision, kind, t.ID, t.Token)
	return t, s.redis.Set(ctx, key, s.mac("payload", payload), 120*time.Second).Err()
}

var assistantClaim = redis.NewScript(`
local v=redis.call('get',KEYS[1])
if v=='claimed:'..ARGV[1] then return 2 end
if v~=ARGV[1] then return 0 end
redis.call('set',KEYS[1],'claimed:'..ARGV[1],'KEEPTTL')
return 1`)

func (s *assistantStore) Claim(ctx context.Context, a assistant.AuthSubject, revision, kind, id, token string, payload any) (bool, error) {
	if !s.ready(a) || !assistant.ValidID(id) || token == "" || len(token) > 128 {
		return false, assistant.ErrInvalid
	}
	key := assistantPrefix + "ticket:" + s.mac(a, revision, kind, id, token)
	n, e := assistantClaim.Run(ctx, s.redis, []string{key}, s.mac("payload", payload)).Int()
	if e != nil {
		return false, assistant.ErrUnavailable
	}
	if n == 0 {
		return false, assistant.ErrStale
	}
	return n == 1, nil
}

// Stable only for this user session. Display selection reconciliation cannot
// authorize a write: Resolve accepts only independently random expiring refs.
func (s *assistantStore) Option(a assistant.AuthSubject, id int64) string {
	return s.mac("option", a, id)[:32]
}
