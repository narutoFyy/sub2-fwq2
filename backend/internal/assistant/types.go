// Package assistant defines the customer-only protocol. No gateway request,
// credentials, billing services or administrator tools enter this package.
package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

var (
	ErrInvalid       = errors.New("invalid")
	ErrDisabled      = errors.New("disabled")
	ErrUnavailable   = errors.New("unavailable")
	ErrLimited       = errors.New("limited")
	ErrStale         = errors.New("stale")
	ErrCommitUnknown = errors.New("check_records")
	modelName        = regexp.MustCompile(`^gemini-[a-z0-9.-]{1,70}$`)
	namePattern      = regexp.MustCompile(`^[\p{Han}a-zA-Z0-9 _-]{1,32}$`)
	secretPattern    = regexp.MustCompile(`(?i)sk-|bearer|private key|://|@|[a-z0-9_]{16,}|(?:[a-z0-9]{4,}-){2,}[a-z0-9]{4,}|[0-9]+\.[0-9]+\.[0-9]+\.|[a-z0-9]+\.(?:com|net|org|cn|io|dev|app)|[<>{}=]`)
)

func Sensitive(s string) bool { return secretPattern.MatchString(s) }

// Match the preflight validation in the drawer. Credential-like runs of
// 16 or more ASCII letters/digits/underscores must not become a stored name.
func ValidName(s string) bool {
	return s != "" && s == strings.TrimSpace(s) && namePattern.MatchString(s) && !Sensitive(s)
}
func ValidID(id string) bool {
	u, e := uuid.Parse(id)
	return e == nil && u != uuid.Nil && u.String() == id
}

type AuthSubject struct {
	UserID          int64
	Role, SessionID string
}

func (s AuthSubject) Valid() bool { return s.UserID > 0 && s.Role == "user" && s.SessionID != "" }

type Config struct {
	Enabled    bool    `json:"enabled"`
	Inference  bool    `json:"inference_enabled"`
	Keys       bool    `json:"prepare_key_enabled"`
	Redeem     bool    `json:"prepare_redeem_enabled"`
	GroupID    int64   `json:"group_id"`
	Model      string  `json:"model"`
	DailyUSD   float64 `json:"daily_usd"`
	DailyTurns int     `json:"daily_turns"`
	Revision   string  `json:"revision,omitempty"`
}

func Defaults() Config { return Config{Model: "gemini-4-hydrogen", DailyUSD: 10, DailyTurns: 1000} }
func (c Config) Valid() bool {
	return c.GroupID >= 0 && (!c.Inference || c.GroupID > 0) && modelName.MatchString(c.Model) && c.DailyUSD > 0 && c.DailyUSD <= 100000 && c.DailyTurns > 0 && c.DailyTurns <= 10000000
}

type Tier struct{ Minute, Daily, Chars, Input, Output int }

func Limits(paid bool) Tier {
	if paid {
		return Tier{6, 40, 1200, 20480, 1000}
	}
	return Tier{2, 8, 600, 16384, 600}
}

// Both rounds may now stream a full answer. Reserve the worst case for
// two byte-bounded requests and settle from provider usage when known.
func (t Tier) Reserve() int64 { return int64(t.Input*3 + t.Output*15) }

type KeyPayload struct {
	Name     string  `json:"name"`
	GroupIDs []int64 `json:"group_ids"`
}
type RedeemPayload struct {
	Code string `json:"code"`
}
type Preview struct {
	Value     float64    `json:"value"`
	ExpiresAt *time.Time `json:"code_expires_at"`
	ID        int64      `json:"-"`
}
type Receipt struct {
	ID     int64   `json:"key_id"`
	Name   string  `json:"name"`
	Groups []int64 `json:"group_ids"`
	Suffix string  `json:"suffix"`
	Status string  `json:"status"`
}
type Ticket struct {
	ID      string    `json:"action_id"`
	Token   string    `json:"action_token"`
	Expires time.Time `json:"expires_at"`
}
type Lease struct {
	Owner, Day string
	Paid       bool
	Reserved   int64
	Explain    bool
}
type Store interface {
	Paid(context.Context, AuthSubject) (bool, error)
	Balance(context.Context, AuthSubject) (Balance, error)
	Usage(context.Context, AuthSubject, time.Time, time.Time, int) (Usage, error)
	Failures(context.Context, AuthSubject, time.Time, time.Time, int) ([]Failure, error)
	Allow(context.Context, AuthSubject, string, string, int, int) error
	Remaining(context.Context, AuthSubject, bool) (int, error)
	Reserve(context.Context, AuthSubject, string, string, bool, Config) (Lease, error)
	Settle(context.Context, Lease, int64, time.Duration) error
	Option(AuthSubject, int64) string
	Ref(context.Context, AuthSubject, int64, string) (string, error)
	Resolve(context.Context, AuthSubject, string) (int64, string, error)
	Issue(context.Context, AuthSubject, string, string, any) (Ticket, error)
	Claim(context.Context, AuthSubject, string, string, string, string, any) (bool, error)
	WriteKey(context.Context, AuthSubject, string, KeyPayload, string, int64) (Receipt, error)
	Replay(context.Context, AuthSubject, string, KeyPayload) (Receipt, error)
}
type Balance struct {
	Amount  string `json:"balance"`
	Frozen  string `json:"frozen"`
	Pending bool   `json:"pending_settlement"`
	Trial   struct {
		State     string     `json:"state"`
		Remaining string     `json:"remaining"`
		Reserved  string     `json:"reserved"`
		Expires   *time.Time `json:"expires_at"`
	} `json:"trial"`
}
type Usage struct {
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
	Requests int64     `json:"requests"`
	Input    int64     `json:"input"`
	Output   int64     `json:"output"`
	Cache    int64     `json:"cache"`
	Actual   string    `json:"actual"`
	Recent   []Use     `json:"recent"`
}
type Use struct {
	At      time.Time `json:"at"`
	Billing string    `json:"billing"`
	Actual  string    `json:"actual"`
	Model   *string   `json:"model"`
}
type Failure struct {
	Category string `json:"category"`
	Status   int    `json:"status"`
	Count    int    `json:"count"`
	Retry    bool   `json:"retryable"`
	Help     string `json:"help"`
}

// Strict enforces exact field names, no duplicate keys, nulls, or trailing
// values. Decode once as a token stream before binding typed inputs.
func Strict(data []byte, v any) error {
	if len(data) == 0 || len(data) > 12288 || !utf8.Valid(data) {
		return ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(data))
	var value func(int) bool
	value = func(depth int) bool {
		if depth > 6 {
			return false
		}
		tok, err := d.Token()
		if err != nil || tok == nil {
			return false
		}
		switch tok {
		case json.Delim('{'):
			seen := map[string]bool{}
			for d.More() {
				k, err := d.Token()
				key, ok := k.(string)
				if err != nil || !ok || key != strings.ToLower(key) || seen[key] || !value(depth+1) {
					return false
				}
				seen[key] = true
			}
			_, err = d.Token()
		case json.Delim('['):
			for d.More() {
				if !value(depth + 1) {
					return false
				}
			}
			_, err = d.Token()
		}
		return err == nil
	}
	if !value(0) {
		return ErrInvalid
	}
	if _, e := d.Token(); e != io.EOF {
		return ErrInvalid
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil {
		return ErrInvalid
	}
	return nil
}

// Only approved, public identifiers may appear in recent usage and quotes.
var catalogModel = regexp.MustCompile(`^(?:gpt-(?:[456](?:\.[0-9]{1,2})?o?(?:-(?:mini|nano|pro|codex|sol))?|image-[0-9.]+)|o[134](?:-mini)?|claude-(?:sonnet|opus|haiku)-[0-9.-]+|gemini-[0-9.]+-(?:pro|flash|hydrogen)|deepseek-(?:chat|reasoner|v[0-9.]+))$`)

func PublicModel(s string) bool { return len(s) <= 80 && catalogModel.MatchString(s) && !Sensitive(s) }
