package modelproxy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Leo-Zh9/stutter/internal/pgenv"
)

var (
	uuidRe   = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	stampRe  = regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?(?:Z|[+-]\d{2}(?::?\d{2})?)?`)
	digitsRe = regexp.MustCompile(`\d+`)
)

// A timestamp this close to the moment of the request was made by the run
// (now(), a fresh row). Older and later ones are data the model reads, so they
// must match exactly. Wide enough for a timestamp printed without its zone.
const fresh = 48 * time.Hour

// Band is a range of integers a database sequence mints into.
type Band struct{ Start, Width int64 }

// Bands converts the database's sequence bands.
func Bands(in []pgenv.Band) []Band {
	out := make([]Band, len(in))
	for i, b := range in {
		out[i] = Band{b.Start, b.Width}
	}
	return out
}

// normalizer replaces the values that legitimately differ between two runs of
// the same app with numbered placeholders, and remembers them in order. The
// same value gets the same number, so which values are equal still counts.
type normalizer struct {
	patterns []*regexp.Regexp
	bands    []Band
	now      time.Time
	seen     map[string]string
	counts   map[string]int
	values   []string
}

func (n *normalizer) mark(kind, v string) string {
	if p, ok := n.seen[v]; ok {
		return p
	}
	p := fmt.Sprintf("<%s:%d>", kind, n.counts[kind])
	n.counts[kind]++
	n.seen[v] = p
	n.values = append(n.values, v)
	return p
}

func (n *normalizer) banded(s string) bool {
	v, err := strconv.ParseInt(s, 10, 64)
	return err == nil && slices.ContainsFunc(n.bands, func(b Band) bool { return v >= b.Start && v-b.Start < b.Width })
}

func (n *normalizer) recent(s string) bool {
	s = strings.Replace(s, " ", "T", 1)
	for _, layout := range []string{"2006-01-02T15:04:05Z07:00", "2006-01-02T15:04:05Z0700", "2006-01-02T15:04:05Z07", "2006-01-02T15:04:05", "2006-01-02T15:04Z07:00", "2006-01-02T15:04"} {
		if t, err := time.Parse(layout, s); err == nil {
			return n.now.Sub(t).Abs() <= fresh
		}
	}
	return false
}

func (n *normalizer) text(s string) string {
	s = uuidRe.ReplaceAllStringFunc(s, func(v string) string { return n.mark("uuid", v) })
	s = stampRe.ReplaceAllStringFunc(s, func(v string) string {
		if !n.recent(v) {
			return v
		}
		return n.mark("time", v)
	})
	// Declared patterns: the first group is the volatile part, else the match.
	for _, re := range n.patterns {
		var b strings.Builder
		last := 0
		for _, m := range re.FindAllStringSubmatchIndex(s, -1) {
			from, to := m[0], m[1]
			if len(m) > 3 && m[2] >= 0 {
				from, to = m[2], m[3]
			}
			if from < last || from == to {
				continue
			}
			b.WriteString(s[last:from])
			b.WriteString(n.mark("value", s[from:to]))
			last = to
		}
		s = b.String() + s[last:]
	}
	if len(n.bands) > 0 {
		s = digitsRe.ReplaceAllStringFunc(s, func(v string) string {
			if !n.banded(v) {
				return v
			}
			return n.mark("id", v)
		})
	}
	return s
}

// walk rewrites a decoded JSON value in a fixed order.
func (n *normalizer) walk(v any) any {
	switch x := v.(type) {
	case string:
		return n.text(x)
	case json.Number:
		if n.banded(x.String()) {
			// A number and the same digits in a string are different inputs.
			return "#" + n.mark("id", x.String())
		}
	case []any:
		out := make([]any, len(x))
		for i, y := range x {
			out[i] = n.walk(y)
		}
		return out
	case map[string]any:
		typ, _ := x["type"].(string)
		out := make(map[string]any, len(x))
		for _, k := range slices.Sorted(maps.Keys(x)) {
			id, isString := x[k].(string)
			switch {
			// Tool call ids are minted per call, and stutter mints new
			// ones for every run.
			case isString && (typ == "tool_use" && k == "id" || typ == "tool_result" && k == "tool_use_id"):
				out[k] = n.mark("call", id)
			// Opaque bytes: nothing inside them is a value to rewrite.
			case typ == "thinking" && k == "signature", (typ == "base64" || typ == "redacted_thinking") && k == "data":
				out[k] = x[k]
			default:
				out[k] = n.walk(x[k])
			}
		}
		return out
	}
	return v
}

// dropCacheControl removes cache breakpoints, which say where to cache and
// are not something the model reads. It does not look inside tool data.
func dropCacheControl(v any) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i, y := range x {
			out[i] = dropCacheControl(y)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, y := range x {
			switch k {
			case "cache_control":
			case "input", "input_schema":
				out[k] = y
			default:
				out[k] = dropCacheControl(y)
			}
		}
		return out
	}
	return v
}

// matchKey hashes everything the model is asked, and returns the volatile
// values it replaced, in placeholder order. Two requests with the same key
// differ only in those values.
func matchKey(req map[string]any, patterns []*regexp.Regexp, bands []Band, now time.Time) (string, []string) {
	n := &normalizer{patterns: patterns, bands: bands, now: now, seen: map[string]string{}, counts: map[string]int{}}
	in := maps.Clone(req)
	for _, k := range []string{"stream", "metadata", "service_tier", "cache_control"} {
		delete(in, k)
	}
	rest := make([]string, 0, len(in))
	for k := range in {
		if k != "system" && k != "tools" && k != "messages" {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	out := map[string]any{}
	for _, k := range rest {
		out[k] = in[k]
	}
	for _, k := range []string{"system", "tools", "messages"} {
		if v, ok := in[k]; ok {
			out[k] = n.walk(dropCacheControl(v))
		}
	}
	b, _ := json.Marshal(out)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), n.values
}

// substitute replaces each key of repl where it stands on its own (not inside
// a longer word or number), in one pass.
func substitute(b []byte, repl map[string]string) []byte {
	var keys []string
	for k, v := range repl {
		if k != v && k != "" {
			keys = append(keys, regexp.QuoteMeta(k))
		}
	}
	if len(keys) == 0 {
		return b
	}
	sort.Slice(keys, func(i, j int) bool {
		return len(keys[i]) > len(keys[j]) || len(keys[i]) == len(keys[j]) && keys[i] < keys[j]
	})
	alnum := func(c byte) bool { return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
	var out bytes.Buffer
	last := 0
	for _, m := range regexp.MustCompile(strings.Join(keys, "|")).FindAllIndex(b, -1) {
		// An escape such as \n before a value does not join it to a word.
		if m[0] > 0 && alnum(b[m[0]-1]) && !(m[0] > 1 && b[m[0]-2] == '\\') || m[1] < len(b) && alnum(b[m[1]]) {
			continue
		}
		out.Write(b[last:m[0]])
		out.WriteString(repl[string(b[m[0]:m[1]])])
		last = m[1]
	}
	out.Write(b[last:])
	return out.Bytes()
}
