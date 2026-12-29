package trace

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Reports and logs are read by more people than the trace is, so credentials
// are taken out of them: by the name of the field that holds them, and by
// value where a recorded header's value turns up elsewhere.

const redacted = "[redacted]"

const secretNames = `passw|passphrase|secret|token|api[-_]?key|access[-_]?key|private[-_]?key|authorization|credential|signature|jwt|csrf|xsrf`

var (
	secretName   = regexp.MustCompile(`(?i)` + secretNames)
	secretHeader = regexp.MustCompile(`(?i)auth|cookie|sess|sid\b|` + secretNames)
	jsonSecret   = regexp.MustCompile(`(?i)("[^"\\]*(?:` + secretNames + `)[^"\\]*"\s*:\s*)"(?:[^"\\]|\\.)*"`)
	formSecret   = regexp.MustCompile(`(?i)((?:^|[?&"\s])[^=&?"\s]*(?:` + secretNames + `)[^=&?"\s]*=)[^&"\s]+`)
)

// plainHeaders are known to carry no credential. Any other header might.
var plainHeaders = map[string]bool{
	"Accept": true, "Accept-Charset": true, "Accept-Language": true, "Cache-Control": true, "Content-Encoding": true,
	"Content-Language": true, "Content-Type": true, "Date": true, "If-Match": true, "If-Modified-Since": true,
	"If-None-Match": true, "If-Unmodified-Since": true, "Origin": true, "Pragma": true, "Prefer": true, "Range": true,
	"Sec-Fetch-Dest": true, "Sec-Fetch-Mode": true, "Sec-Fetch-Site": true, "Traceparent": true, "User-Agent": true,
	"X-Requested-With": true, DefaultKeyHeader: true,
}

// PlainHeader reports whether a recorded header can be shown to anyone.
func PlainHeader(name, keyHeader string) bool {
	return plainHeaders[http.CanonicalHeaderKey(name)] || strings.EqualFold(name, keyHeader)
}

// SecretName reports whether a field of this name usually holds a credential.
func SecretName(name string) bool { return secretName.MatchString(name) }

// RedactFields blanks the values of credential-named JSON fields and form or
// query parameters in a line of text.
func RedactFields(s string) string {
	s = jsonSecret.ReplaceAllString(s, `${1}"`+redacted+`"`)
	return formSecret.ReplaceAllString(s, "${1}"+redacted)
}

// Redactor takes a trace's credentials out of text.
type Redactor struct{ values *strings.Replacer }

// NewRedactor collects the credentials the trace's headers and JSON bodies
// carry, and extra ones, such as those the config supplies.
func NewRedactor(tr []Entry, keyHeader string, extra ...string) *Redactor {
	var vals []string
	add := func(v string, min int) {
		if v = strings.Trim(v, `"`); len(v) >= min {
			vals = append(vals, v)
		}
	}
	for _, v := range extra {
		add(v, 6)
		if _, cred, ok := strings.Cut(v, " "); ok {
			add(cred, 6)
		}
	}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, y := range x {
				if s, ok := y.(string); ok && SecretName(k) {
					add(s, 6)
				}
				walk(y)
			}
		case []any:
			for _, y := range x {
				walk(y)
			}
		}
	}
	for _, e := range tr {
		var body any
		if json.Unmarshal(e.Body, &body) == nil {
			walk(body)
		}
		for name, v := range e.Headers {
			switch {
			case PlainHeader(name, keyHeader) || !secretHeader.MatchString(name):
			case strings.EqualFold(name, "Cookie"):
				for _, c := range strings.Split(v, ";") {
					k, val, _ := strings.Cut(strings.TrimSpace(c), "=")
					if secretHeader.MatchString(k) {
						add(val, 6)
					} else {
						add(val, 20) // a theme or a locale is not a credential
					}
				}
			default:
				add(v, 6)
				if _, cred, ok := strings.Cut(v, " "); ok {
					add(cred, 6)
				}
			}
		}
	}
	// The longest first, so that a value inside another leaves no remainder.
	sort.Slice(vals, func(i, j int) bool {
		if len(vals[i]) != len(vals[j]) {
			return len(vals[i]) > len(vals[j])
		}
		return vals[i] < vals[j]
	})
	var pairs []string
	for _, v := range slices.Compact(vals) {
		pairs = append(pairs, v, redacted)
	}
	return &Redactor{strings.NewReplacer(pairs...)}
}

// Line is s without credentials.
func (r *Redactor) Line(s string) string { return RedactFields(r.values.Replace(s)) }
