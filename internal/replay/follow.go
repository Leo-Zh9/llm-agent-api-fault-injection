package replay

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Leo-Zh9/stutter/internal/pgenv"
	"github.com/Leo-Zh9/stutter/internal/trace"
)

// Minted is a value the service made up in a response that a later request of
// a schedule sends back.
type Minted struct {
	Name  string // id1, id2, ...: {id1} stands for it in the requests
	Value string // as recorded
	Seq   int    // the request whose response carries it
	Key   string // the JSON field holding it there
	N     int    // which field of that name in the response, from 1

	number bool
}

// Templates returns the scheduled requests with {idN} wherever the replayer
// would put a live id in place of a recorded one, for a script that has to do
// the same without it. lost lists the requests whose response holds such a
// value outside any JSON object field, where a script cannot read it back.
func Templates(tr []trace.Entry, seqs []int, bands []pgenv.Band) (reqs map[int]trace.Entry, ids []Minted, lost []int) {
	include := map[int]bool{}
	for _, q := range seqs {
		include[q] = true
	}
	c := &client{cfg: Config{Bands: bands}}
	// A value is the service's own if no request up to the one it answered
	// had sent it.
	sent, known := map[string]bool{}, map[string]bool{}
	var all []Minted
	for _, e := range tr {
		sentBy(e, sent)
		if !include[e.Seq] {
			continue
		}
		for _, f := range c.fields(e.RespBody) {
			if sent[f.Value] || known[f.Value] {
				continue
			}
			m := Minted{Value: f.Value, Seq: e.Seq, Key: f.Key, number: f.number}
			if m.Key != "" {
				m.N = nth(e.RespBody, m.Key, m.Value)
			}
			if m.N > 0 {
				known[m.Value] = true
			}
			all = append(all, m)
		}
	}
	before := func(cands []Minted) map[int]trace.Entry {
		out := map[int]trace.Entry{}
		var ready []Minted
		for _, e := range tr {
			if include[e.Seq] {
				out[e.Seq] = c.template(e, ready)
			}
			for _, m := range cands {
				if m.Seq == e.Seq {
					ready = append(ready, m)
				}
			}
		}
		return out
	}
	// Name only the values that some later request uses.
	for i := range all {
		all[i].Name = fmt.Sprintf("id%d", i+1)
	}
	trial := before(all)
	used := func(m Minted) bool {
		for _, e := range trial {
			s := e.Path + string(e.Body)
			for _, v := range e.Headers {
				s += v
			}
			if strings.Contains(s, "{"+m.Name+"}") {
				return true
			}
		}
		return false
	}
	for _, m := range all {
		switch {
		case !used(m):
		case m.N > 0:
			ids = append(ids, m)
		case !known[m.Value] && !slices.Contains(lost, m.Seq):
			lost = append(lost, m.Seq)
		}
	}
	for i := range ids {
		ids[i].Name = fmt.Sprintf("id%d", i+1)
	}
	return before(ids), ids, lost
}

// template rewrites one request as the replayer would, with a placeholder as
// each live value.
func (c *client) template(e trace.Entry, ids []Minted) trace.Entry {
	// A number's place is held by one that no id reaches, then renamed: the
	// body has to stay JSON while it is rewritten.
	const hold = int64(8_000_000_000_000_000_000)
	c.subst, c.nums = map[string]string{}, map[int64]int64{}
	var names []string
	for i, m := range ids {
		if n, err := strconv.ParseInt(m.Value, 10, 64); err == nil && m.number {
			c.nums[n] = hold + int64(i)
			names = append(names, strconv.FormatInt(hold+int64(i), 10), "{"+m.Name+"}")
		} else {
			c.subst[m.Value] = "{" + m.Name + "}"
		}
	}
	r := strings.NewReplacer(names...)
	out := e
	out.Path = r.Replace(c.rewritePath(e.Path))
	if e.BodyEncoding == "" { // ids are only rewritten in JSON
		if b := r.Replace(string(c.rewrite(e.Body))); strings.Contains(b, "{id") {
			out.Body = json.RawMessage(b)
		}
	}
	if e.Headers != nil {
		out.Headers = map[string]string{}
		for k, v := range e.Headers {
			out.Headers[k] = c.rewriteHeader(k, v)
		}
	}
	return out
}

type field struct {
	Key, Value string
	number     bool
}

// fields lists the values in a response that the replayer would map: strings
// that look like ids, and integers inside a sequence's band. Key is empty for
// a value that is not an object field.
func (c *client) fields(body []byte) []field {
	v, err := decodeNum(body)
	if err != nil {
		return nil
	}
	var out []field
	var walk func(key string, v any)
	walk = func(key string, v any) {
		switch x := v.(type) {
		case string:
			if looksLikeID(x) {
				out = append(out, field{Key: key, Value: x})
			}
		case json.Number:
			if n, err := x.Int64(); err == nil && c.inBand(n) {
				out = append(out, field{Key: key, Value: x.String(), number: true})
			}
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				walk(k, x[k])
			}
		case []any:
			for _, y := range x {
				walk("", y)
			}
		}
	}
	walk("", v)
	return out
}

// nth is which of a response's "key" fields holds value, counted from 1 the
// way repro.sh reads them: the text is cut at brackets and commas, and each
// piece that is a "key": value pair counts. 0: it cannot be read that way.
func nth(body []byte, key, value string) int {
	re := regexp.MustCompile(`^\s*"` + regexp.QuoteMeta(key) + `"\s*:\s*"?([^"]*)"?\s*$`)
	n := 0
	for _, piece := range strings.FieldsFunc(string(body), func(r rune) bool { return strings.ContainsRune("{}[],\n", r) }) {
		if m := re.FindStringSubmatch(piece); m != nil {
			n++
			if m[1] == value {
				return n
			}
		}
	}
	return 0
}

// sentBy adds every value a request carries to set.
func sentBy(e trace.Entry, set map[string]bool) {
	path, query, _ := strings.Cut(e.Path, "?")
	for _, s := range strings.FieldsFunc(path+"&"+query, func(r rune) bool { return strings.ContainsRune("/&=", r) }) {
		set[s] = true
	}
	for _, v := range e.Headers {
		set[v] = true
		for _, s := range strings.FieldsFunc(v, func(r rune) bool { return strings.ContainsRune(" ;=", r) }) {
			set[s] = true
		}
	}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			set[x] = true
		case json.Number:
			set[x.String()] = true
		case map[string]any:
			for _, y := range x {
				walk(y)
			}
		case []any:
			for _, y := range x {
				walk(y)
			}
		}
	}
	if v, err := decodeNum(e.Payload()); err == nil {
		walk(v)
	}
}
