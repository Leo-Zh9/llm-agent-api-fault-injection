// Package trace defines the recorded request log and the recording proxy.
package trace

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// Kind separates calls a client makes (api) from deliveries a provider makes
// to the service (webhook). They have different retry rights.
type Kind string

const (
	API     Kind = "api"
	Webhook Kind = "webhook"
)

// Entry is one recorded request and the response the service gave.
type Entry struct {
	Seq     int               `json:"seq"`
	Kind    Kind              `json:"kind"`
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    json.RawMessage   `json:"body,omitempty"`
	// BodyEncoding says Body is a JSON string standing for a request body
	// that is not JSON: "text" or "base64". Empty: Body is the body.
	BodyEncoding string          `json:"body_encoding,omitempty"`
	Status       int             `json:"status"`
	RespBody     json.RawMessage `json:"resp_body,omitempty"`
}

// Payload is the request body as the sender sends it.
func (e Entry) Payload() []byte {
	if e.BodyEncoding == "" {
		return e.Body
	}
	var s string
	json.Unmarshal(e.Body, &s)
	if e.BodyEncoding == "base64" {
		b, _ := base64.StdEncoding.DecodeString(s)
		return b
	}
	return []byte(s)
}

// setBody keeps a JSON body as it is and any other one in an encoding that
// gives back the same bytes.
func (e *Entry) setBody(b []byte) {
	switch {
	case len(b) == 0 || json.Valid(b):
		e.Body = asJSON(b)
	case utf8.Valid(b):
		e.BodyEncoding = "text"
		e.Body, _ = json.Marshal(string(b))
	default:
		e.BodyEncoding = "base64"
		e.Body, _ = json.Marshal(base64.StdEncoding.EncodeToString(b))
	}
}

// DefaultKeyHeader is the idempotency header most APIs use.
const DefaultKeyHeader = "Idempotency-Key"

// Key returns the idempotency key carried in the named header, if any.
func (e Entry) Key(header string) string {
	for k, v := range e.Headers {
		if strings.EqualFold(k, header) {
			return v
		}
	}
	return ""
}

// Retryable reports whether a well-behaved sender may resend this request:
// a provider may always redeliver a webhook, and a client may retry an API
// call only when it carries an idempotency key.
func (e Entry) Retryable(keyHeader string) bool {
	return e.Kind == Webhook || e.Key(keyHeader) != ""
}

func Read(path string) ([]Entry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Entry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		var e Entry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, sc.Err()
}

func Write(path string, entries []Entry) error {
	var buf bytes.Buffer
	for _, e := range entries {
		b, err := json.Marshal(e)
		if err != nil {
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	return WritePrivate(path, buf.Bytes(), 0o600)
}

// WritePrivate replaces path with a new file of the given owner-only mode:
// recorded requests carry credentials, and writing over an existing file
// would keep its mode.
func WritePrivate(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".stutter-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(mode)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Recorder is a reverse proxy that forwards to an upstream service and logs
// every request/response pair as an Entry.
type Recorder struct {
	proxy         *httputil.ReverseProxy
	webhookPrefix string
	drop          map[string]bool
	mu            sync.Mutex
	entries       []Entry
}

// transportHeaders describe one connection or one signing moment, not the
// request. The replayer makes its own, and signs Stripe deliveries when it
// sends them.
var transportHeaders = []string{
	"Accept-Encoding", "Connection", "Content-Length", "Expect", "Host", "Keep-Alive",
	"Proxy-Authenticate", "Proxy-Authorization", "Proxy-Connection", "Stripe-Signature",
	"Te", "Trailer", "Transfer-Encoding", "Upgrade",
}

// NewRecorder proxies to upstream and keeps each request's headers, apart
// from the transport ones and those named in drop: values the config supplies
// at replay time, which then never reach the trace file.
func NewRecorder(upstream *url.URL, webhookPrefix string, drop ...string) *Recorder {
	d := map[string]bool{}
	for _, h := range append(drop, transportHeaders...) {
		d[http.CanonicalHeaderKey(h)] = true
	}
	return &Recorder{proxy: httputil.NewSingleHostReverseProxy(upstream), webhookPrefix: webhookPrefix, drop: d}
}

// keep picks the headers to record from a request.
func (r *Recorder) keep(h http.Header) map[string]string {
	hop := map[string]bool{}
	for _, v := range h.Values("Connection") {
		for _, name := range strings.Split(v, ",") {
			hop[http.CanonicalHeaderKey(strings.TrimSpace(name))] = true
		}
	}
	out := map[string]string{}
	for name, vals := range h {
		if r.drop[name] || hop[name] {
			continue
		}
		sep := ", "
		if name == "Cookie" {
			sep = "; "
		}
		if v := strings.Join(vals, sep); v != "" {
			out[name] = v
		}
	}
	return out
}

func (r *Recorder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	req.Body = io.NopCloser(bytes.NewReader(body))
	headers := r.keep(req.Header)
	// An uncompressed response, so the ids in it can be read.
	req.Header.Del("Accept-Encoding")
	rec := &capture{ResponseWriter: w, status: 200}
	r.proxy.ServeHTTP(rec, req)

	e := Entry{Kind: API, Method: req.Method, Path: req.URL.RequestURI(), Headers: headers, Status: rec.status}
	if r.webhookPrefix != "" && strings.HasPrefix(req.URL.Path, r.webhookPrefix) {
		e.Kind = Webhook
	}
	e.setBody(body)
	e.RespBody = asJSON(rec.buf.Bytes())
	r.mu.Lock()
	e.Seq = len(r.entries)
	r.entries = append(r.entries, e)
	r.mu.Unlock()
}

func (r *Recorder) Entries() []Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Entry(nil), r.entries...)
}

// asJSON keeps a body as raw JSON when it is JSON, else as a JSON string.
func asJSON(b []byte) json.RawMessage {
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return nil
	}
	if json.Valid(b) {
		return json.RawMessage(append([]byte(nil), b...))
	}
	s, _ := json.Marshal(string(b))
	return s
}

type capture struct {
	http.ResponseWriter
	status int
	buf    bytes.Buffer
}

func (c *capture) WriteHeader(code int) { c.status = code; c.ResponseWriter.WriteHeader(code) }
func (c *capture) Write(b []byte) (int, error) {
	c.buf.Write(b)
	return c.ResponseWriter.Write(b)
}

// Rule widens which API calls a well-behaved client may retry, for services
// that key a request by a field in its body rather than by a header.
//
//	{"method": "POST", "path": "/chat", "body_key": "message_id"}
//	{"method": "POST", "path": "/threads/*/resume", "resume": {"thread": "path:2"}}
//
// A body_key rule makes a request retryable when that dotted JSON path holds
// a non-empty value: a per-action id the server can dedupe on. A resume rule
// marks a request that answers a pending interrupt (an approval): it carries
// no per-action id, but an interrupt can be answered only once, so a second
// copy is a duplicate by definition. Which faults a resume admits depends on
// whether an interrupt is pending before and after it (see replay.Faults).
type Rule struct {
	Method  string      `json:"method,omitempty"`
	Path    string      `json:"path"`
	BodyKey string      `json:"body_key,omitempty"`
	Resume  *ResumeRule `json:"resume,omitempty"`
}

// ResumeRule says where the thread id is: "path:N" (the Nth path segment,
// counting from 1 after the leading slash) or "body:dotted.path".
type ResumeRule struct {
	Thread string `json:"thread"`
}

// Match reports whether the rule applies to an entry.
func (r Rule) Match(e Entry) bool {
	if e.Kind != API || (r.Method != "" && !strings.EqualFold(r.Method, e.Method)) {
		return false
	}
	path := e.Path
	if i := strings.IndexByte(path, '?'); i >= 0 {
		path = path[:i]
	}
	want := strings.Split(strings.Trim(r.Path, "/"), "/")
	got := strings.Split(strings.Trim(path, "/"), "/")
	if len(want) != len(got) {
		return false
	}
	for i := range want {
		if want[i] != "*" && want[i] != got[i] {
			return false
		}
	}
	return true
}

// Policy is the client's retry rights: the idempotency header plus rules.
type Policy struct {
	KeyHeader string
	Rules     []Rule
}

// RuleFor returns the first rule that matches e, if any.
func (p Policy) RuleFor(e Entry) *Rule {
	for i := range p.Rules {
		if p.Rules[i].Match(e) {
			return &p.Rules[i]
		}
	}
	return nil
}

// Retryable reports whether a well-behaved sender may resend e: a webhook,
// a call carrying the idempotency header, a call whose body_key holds a
// value, or a resume of a pending interrupt.
func (p Policy) Retryable(e Entry) bool {
	h := p.KeyHeader
	if h == "" {
		h = DefaultKeyHeader
	}
	if e.Retryable(h) {
		return true
	}
	r := p.RuleFor(e)
	if r == nil {
		return false
	}
	if r.Resume != nil {
		return true
	}
	if r.BodyKey != "" {
		var v any
		if json.Unmarshal(e.Body, &v) != nil {
			return false
		}
		s := fmt.Sprint(Dotted(v, r.BodyKey))
		return Dotted(v, r.BodyKey) != nil && s != ""
	}
	return false
}

// Resume returns the rule's thread id for e, or "" when e is not a resume.
func (p Policy) Resume(e Entry) (string, bool) {
	r := p.RuleFor(e)
	if r == nil || r.Resume == nil {
		return "", false
	}
	where := r.Resume.Thread
	switch {
	case strings.HasPrefix(where, "path:"):
		n, err := strconv.Atoi(strings.TrimPrefix(where, "path:"))
		path := e.Path
		if i := strings.IndexByte(path, '?'); i >= 0 {
			path = path[:i]
		}
		segs := strings.Split(strings.Trim(path, "/"), "/")
		if err != nil || n < 1 || n > len(segs) {
			return "", false
		}
		return segs[n-1], true
	case strings.HasPrefix(where, "body:"):
		var v any
		if json.Unmarshal(e.Body, &v) != nil {
			return "", false
		}
		s, ok := Dotted(v, strings.TrimPrefix(where, "body:")).(string)
		return s, ok
	}
	return "", false
}

// Dotted follows a dotted path through decoded JSON objects.
func Dotted(v any, path string) any {
	for _, k := range strings.Split(path, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}
