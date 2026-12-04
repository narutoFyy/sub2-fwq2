package service

import (
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"sort"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
)

const (
	maxRefusalFingerprintDepth = 16
	maxRefusalFingerprintBytes = 2 * 1024 * 1024 // 2 MiB bounded scan per request
)

// AnthropicRefusalFingerprints holds single-pass canonical hashes for an
// Anthropic /v1/messages request body (excluding volatile fields such as
// cache_control, stream, metadata, max_tokens, etc.).
type AnthropicRefusalFingerprints struct {
	FullHash   string
	PrefixHash string
}

// ComputeAnthropicRefusalFingerprints computes both FullHash (system + all
// messages) and PrefixHash (system + messages[0..n-2] when n>=2, or
// system + messages[0] when n==1) in a single bounded pass over body.
func ComputeAnthropicRefusalFingerprints(body []byte) AnthropicRefusalFingerprints {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return AnthropicRefusalFingerprints{}
	}
	root := gjson.ParseBytes(body)
	if !root.IsObject() {
		return AnthropicRefusalFingerprints{}
	}

	hFull := sha256.New()
	hPrefix := sha256.New()
	budget := maxRefusalFingerprintBytes

	// 1. Canonicalize top-level "system" into both Full and Prefix hashes.
	sys := root.Get("system")
	if sys.Exists() {
		writeRefusalCanonicalLabel(hFull, "system:")
		writeRefusalCanonicalLabel(hPrefix, "system:")
		writeRefusalCanonicalValue(hFull, hPrefix, sys, 0, &budget)
	}

	// 2. Canonicalize "messages" array.
	msgs := root.Get("messages")
	if msgs.IsArray() {
		arr := msgs.Array()
		n := len(arr)
		writeRefusalCanonicalLabel(hFull, "messages:[")
		writeRefusalCanonicalLabel(hPrefix, "messages:[")
		for i, msg := range arr {
			var pHash hash.Hash
			if n == 1 || i < n-1 {
				pHash = hPrefix
			}
			writeRefusalCanonicalLabel(hFull, "#")
			if pHash != nil {
				writeRefusalCanonicalLabel(pHash, "#")
			}
			writeRefusalCanonicalValue(hFull, pHash, msg, 0, &budget)
		}
		writeRefusalCanonicalLabel(hFull, "]")
		writeRefusalCanonicalLabel(hPrefix, "]")
	}

	return AnthropicRefusalFingerprints{
		FullHash:   hex.EncodeToString(hFull.Sum(nil)),
		PrefixHash: hex.EncodeToString(hPrefix.Sum(nil)),
	}
}

func writeRefusalCanonicalLabel(h hash.Hash, s string) {
	if h == nil {
		return
	}
	_, _ = h.Write([]byte(s))
}

func writeRefusalCanonicalValue(h1, h2 hash.Hash, v gjson.Result, depth int, budget *int) {
	if *budget <= 0 {
		writeRefusalCanonicalLabel(h1, "!truncated")
		writeRefusalCanonicalLabel(h2, "!truncated")
		return
	}
	if depth > maxRefusalFingerprintDepth {
		writeRefusalCanonicalLabel(h1, "!depth")
		writeRefusalCanonicalLabel(h2, "!depth")
		return
	}

	switch v.Type {
	case gjson.Null:
		writeRefusalCanonicalLabel(h1, "null;")
		writeRefusalCanonicalLabel(h2, "null;")
	case gjson.True:
		writeRefusalCanonicalLabel(h1, "true;")
		writeRefusalCanonicalLabel(h2, "true;")
	case gjson.False:
		writeRefusalCanonicalLabel(h1, "false;")
		writeRefusalCanonicalLabel(h2, "false;")
	case gjson.Number:
		// Use raw token to preserve large integer precision without float64 loss.
		raw := strings.TrimSpace(v.Raw)
		*budget -= len(raw)
		writeRefusalCanonicalLabel(h1, "n:"+raw+";")
		writeRefusalCanonicalLabel(h2, "n:"+raw+";")
	case gjson.String:
		s := v.String()
		if len(s) > *budget {
			s = s[:*budget]
		}
		*budget -= len(s)
		lenStr := strconv.Itoa(len(s))
		writeRefusalCanonicalLabel(h1, "s:"+lenStr+":"+s+";")
		writeRefusalCanonicalLabel(h2, "s:"+lenStr+":"+s+";")
	case gjson.JSON:
		if v.IsArray() {
			writeRefusalCanonicalLabel(h1, "[")
			writeRefusalCanonicalLabel(h2, "[")
			v.ForEach(func(_, child gjson.Result) bool {
				writeRefusalCanonicalValue(h1, h2, child, depth+1, budget)
				return *budget > 0
			})
			writeRefusalCanonicalLabel(h1, "]")
			writeRefusalCanonicalLabel(h2, "]")
			return
		}
		if v.IsObject() {
			type kv struct {
				key string
				val gjson.Result
			}
			var pairs []kv
			v.ForEach(func(k, val gjson.Result) bool {
				key := k.String()
				// Exclude volatile cache_control blocks so cache breakpoint shifts
				// never evade fingerprint matching.
				if key == "cache_control" {
					return true
				}
				pairs = append(pairs, kv{key: key, val: val})
				return true
			})
			sort.Slice(pairs, func(i, j int) bool {
				return pairs[i].key < pairs[j].key
			})
			writeRefusalCanonicalLabel(h1, "{")
			writeRefusalCanonicalLabel(h2, "{")
			for _, p := range pairs {
				*budget -= len(p.key)
				writeRefusalCanonicalLabel(h1, "k:"+p.key+"=")
				writeRefusalCanonicalLabel(h2, "k:"+p.key+"=")
				writeRefusalCanonicalValue(h1, h2, p.val, depth+1, budget)
				if *budget <= 0 {
					break
				}
			}
			writeRefusalCanonicalLabel(h1, "}")
			writeRefusalCanonicalLabel(h2, "}")
		}
	}
}
