package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"sort"
	"strconv"
	"strings"
)

const (
	maxRefusalFingerprintInputBytes  = 4 * 1024 * 1024 // 4 MiB hard pre-parse cap
	maxRefusalFingerprintSystemBytes = 512 * 1024      // 512 KiB dedicated system budget
	maxRefusalFingerprintMsgBytes    = 1536 * 1024     // 1.5 MiB dedicated messages budget
	maxRefusalFingerprintDepth       = 16
	maxRefusalFingerprintNodes       = 8192
	maxRefusalFingerprintMapKeys     = 256
)

// AnthropicRefusalFingerprints holds single-pass canonical hashes for an
// Anthropic /v1/messages request body (excluding volatile fields such as
// Anthropic protocol cache_control, stream, metadata, max_tokens, etc.).
type AnthropicRefusalFingerprints struct {
	FullHash    string // system + messages[0..n-1]
	PrefixHash  string // system + messages[0..n-2] (when n >= 2)
	Prefix2Hash string // system + messages[0..n-3] (when n >= 3)
	Truncated   bool
}

type fpBudget struct {
	bytes int
	nodes int
}

func (b *fpBudget) consumeBytes(n int) bool {
	if n < 0 {
		return true
	}
	b.bytes -= n
	return b.bytes >= 0
}

func (b *fpBudget) consumeNode() bool {
	b.nodes--
	return b.nodes >= 0
}

// ComputeAnthropicRefusalFingerprints computes FullHash, PrefixHash, and
// Prefix2Hash in a single bounded pass using json.Decoder with UseNumber
// (lossless large integers). Exceeding any budget suppresses every digest.
func ComputeAnthropicRefusalFingerprints(body []byte) AnthropicRefusalFingerprints {
	if len(body) > maxRefusalFingerprintInputBytes {
		return AnthropicRefusalFingerprints{Truncated: true}
	}
	if len(body) == 0 {
		return AnthropicRefusalFingerprints{}
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()

	tok, err := dec.Token()
	if err != nil {
		return AnthropicRefusalFingerprints{}
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return AnthropicRefusalFingerprints{}
	}

	var sysHashBytes []byte
	var msgDigests [][]byte
	sysTruncated := false
	msgTruncated := false

	topBudget := fpBudget{bytes: maxRefusalFingerprintInputBytes, nodes: maxRefusalFingerprintNodes}

	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return AnthropicRefusalFingerprints{}
		}
		key, ok := keyTok.(string)
		if !ok {
			return AnthropicRefusalFingerprints{}
		}
		if !topBudget.consumeNode() {
			return AnthropicRefusalFingerprints{Truncated: true}
		}

		switch key {
		case "system":
			h := sha256.New()
			sb := fpBudget{bytes: maxRefusalFingerprintSystemBytes, nodes: maxRefusalFingerprintNodes / 2}
			if err := hashDecoderValue(dec, h, 0, &sb, fpPathSystem, &sysTruncated); err != nil {
				return fingerprintFailure(err)
			}
			if sysTruncated {
				return AnthropicRefusalFingerprints{Truncated: true}
			}
			sysHashBytes = h.Sum(nil)
		case "messages":
			t, err := dec.Token()
			if err != nil {
				return AnthropicRefusalFingerprints{}
			}
			d, ok := t.(json.Delim)
			if !ok {
				// Non-array messages (e.g. null): skip.
				continue
			}
			if d != '[' {
				return AnthropicRefusalFingerprints{}
			}
			mb := fpBudget{bytes: maxRefusalFingerprintMsgBytes, nodes: maxRefusalFingerprintNodes}
			for dec.More() {
				mh := sha256.New()
				if err := hashDecoderValue(dec, mh, 1, &mb, fpPathMessage, &msgTruncated); err != nil {
					return fingerprintFailure(err)
				}
				if msgTruncated {
					break
				}
				msgDigests = append(msgDigests, mh.Sum(nil))
			}
			if !msgTruncated {
				endTok, err := dec.Token()
				if err != nil {
					return AnthropicRefusalFingerprints{}
				}
				if endDelim, ok := endTok.(json.Delim); !ok || endDelim != ']' {
					return AnthropicRefusalFingerprints{}
				}
			} else {
				// Drain remaining messages array tokens? No, stop immediately to stay bounded.
				break
			}
		default:
			if err := skipDecoderValue(dec, 0, &topBudget); err != nil {
				return fingerprintFailure(err)
			}
		}
		if msgTruncated {
			break
		}
	}

	if !msgTruncated {
		endTok, err := dec.Token()
		if err != nil {
			return AnthropicRefusalFingerprints{}
		}
		if endDelim, ok := endTok.(json.Delim); !ok || endDelim != '}' {
			return AnthropicRefusalFingerprints{}
		}
		// Ensure no trailing garbage after root object.
		if _, err := dec.Token(); err != io.EOF {
			return AnthropicRefusalFingerprints{}
		}
	}

	if sysTruncated || msgTruncated {
		return AnthropicRefusalFingerprints{Truncated: true}
	}
	if len(msgDigests) == 0 {
		return AnthropicRefusalFingerprints{Truncated: sysTruncated || msgTruncated}
	}

	combine := func(count int) string {
		h := sha256.New()
		if len(sysHashBytes) > 0 {
			_, _ = h.Write([]byte("sys:"))
			_, _ = h.Write(sysHashBytes)
		}
		_, _ = h.Write([]byte("msgs:"))
		for i := 0; i < count; i++ {
			_, _ = h.Write(msgDigests[i])
		}
		return hex.EncodeToString(h.Sum(nil))
	}

	n := len(msgDigests)
	out := AnthropicRefusalFingerprints{
		Truncated: sysTruncated || msgTruncated,
	}
	if !msgTruncated && n > 0 {
		out.FullHash = combine(n)
		if n >= 2 {
			out.PrefixHash = combine(n - 1)
		}
		if n >= 3 {
			out.Prefix2Hash = combine(n - 2)
		}
	}
	return out
}

type fpPathKind uint8

const (
	fpPathOther fpPathKind = iota
	fpPathSystem
	fpPathSystemItem
	fpPathMessage
	fpPathMessageObj
	fpPathMessageContent
	fpPathMessageContentItem
)

func childPathKind(parent fpPathKind, key string) fpPathKind {
	switch parent {
	case fpPathMessageObj:
		if key == "content" {
			return fpPathMessageContent
		}
	}
	return fpPathOther
}

func arrayElemPathKind(parent fpPathKind) fpPathKind {
	switch parent {
	case fpPathSystem:
		return fpPathSystemItem
	case fpPathMessage:
		return fpPathMessageObj
	case fpPathMessageContent:
		return fpPathMessageContentItem
	default:
		return fpPathOther
	}
}

func shouldExcludeCacheControl(pathKind fpPathKind, key string) bool {
	if key != "cache_control" {
		return false
	}
	return pathKind == fpPathSystemItem || pathKind == fpPathMessageContentItem
}

func hashDecoderValue(dec *json.Decoder, h hash.Hash, depth int, budget *fpBudget, pathKind fpPathKind, truncated *bool) error {
	if *truncated || depth > maxRefusalFingerprintDepth || !budget.consumeNode() {
		*truncated = true
		return nil
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch v := tok.(type) {
	case nil:
		_, _ = h.Write([]byte("null;"))
	case bool:
		if v {
			_, _ = h.Write([]byte("true;"))
		} else {
			_, _ = h.Write([]byte("false;"))
		}
	case json.Number:
		raw := strings.TrimSpace(v.String())
		if !budget.consumeBytes(len(raw)) {
			*truncated = true
			return nil
		}
		_, _ = h.Write([]byte("n:" + raw + ";"))
	case float64:
		raw := strconv.FormatFloat(v, 'g', -1, 64)
		if !budget.consumeBytes(len(raw)) {
			*truncated = true
			return nil
		}
		_, _ = h.Write([]byte("n:" + raw + ";"))
	case string:
		if !budget.consumeBytes(len(v)) {
			*truncated = true
			return nil
		}
		_, _ = h.Write([]byte("s:" + strconv.Itoa(len(v)) + ":"))
		_, _ = h.Write([]byte(v))
		_, _ = h.Write([]byte(";"))
	case json.Delim:
		switch v {
		case '[':
			_, _ = h.Write([]byte("["))
			elemKind := arrayElemPathKind(pathKind)
			for dec.More() {
				if err := hashDecoderValue(dec, h, depth+1, budget, elemKind, truncated); err != nil {
					return err
				}
				if *truncated {
					return nil
				}
			}
			end, err := dec.Token()
			if err != nil {
				return err
			}
			if d, ok := end.(json.Delim); !ok || d != ']' {
				return io.ErrUnexpectedEOF
			}
			_, _ = h.Write([]byte("]"))
		case '{':
			type kv struct {
				key    string
				digest []byte
			}
			var pairs []kv
			objKind := pathKind
			if objKind == fpPathMessage {
				objKind = fpPathMessageObj
			}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return err
				}
				k, ok := kt.(string)
				if !ok {
					return io.ErrUnexpectedEOF
				}
				if !budget.consumeBytes(len(k)) {
					*truncated = true
					return nil
				}
				if shouldExcludeCacheControl(objKind, k) {
					if err := skipDecoderValue(dec, depth+1, budget); err != nil {
						return err
					}
					continue
				}
				if len(pairs) >= maxRefusalFingerprintMapKeys {
					*truncated = true
					return nil
				}
				vh := sha256.New()
				if err := hashDecoderValue(dec, vh, depth+1, budget, childPathKind(objKind, k), truncated); err != nil {
					return err
				}
				if *truncated {
					return nil
				}
				pairs = append(pairs, kv{key: k, digest: vh.Sum(nil)})
			}
			end, err := dec.Token()
			if err != nil {
				return err
			}
			if d, ok := end.(json.Delim); !ok || d != '}' {
				return io.ErrUnexpectedEOF
			}
			sort.Slice(pairs, func(i, j int) bool {
				return pairs[i].key < pairs[j].key
			})
			_, _ = h.Write([]byte("{"))
			for _, p := range pairs {
				_, _ = h.Write([]byte("k:" + strconv.Itoa(len(p.key)) + ":" + p.key + "="))
				_, _ = h.Write(p.digest)
			}
			_, _ = h.Write([]byte("}"))
		default:
			return io.ErrUnexpectedEOF
		}
	}
	return nil
}

func skipDecoderValue(dec *json.Decoder, depth int, budget *fpBudget) error {
	if depth > maxRefusalFingerprintDepth || !budget.consumeNode() {
		return errFingerprintBudget
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '[':
		for dec.More() {
			if err := skipDecoderValue(dec, depth+1, budget); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		return err
	case '{':
		for dec.More() {
			if _, err := dec.Token(); err != nil {
				return err
			}
			if err := skipDecoderValue(dec, depth+1, budget); err != nil {
				return err
			}
		}
		_, err := dec.Token()
		return err
	}
	return nil
}

var errFingerprintBudget = errors.New("refusal fingerprint budget exceeded")

func fingerprintFailure(err error) AnthropicRefusalFingerprints {
	return AnthropicRefusalFingerprints{Truncated: errors.Is(err, errFingerprintBudget)}
}
