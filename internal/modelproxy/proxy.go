// Package modelproxy is a model server for the Anthropic Messages API that
// records real replies once and serves them again. In record mode it answers
// from the cassette when it can and otherwise forwards the request, under a
// hard spend cap; in replay mode it only answers from the cassette, and a
// request with no matching recording is a miss: the run diverged.
//
// The real API key is used only for the forwarded request. It is never sent
// to the service under test, logged, or written to the cassette or ledger.
package modelproxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	Record = "record"
	Replay = "replay"

	DefaultUpstream = "https://api.anthropic.com"
	maxBody         = 32 << 20
)

type Options struct {
	Mode     string // Record or Replay
	Cassette string // JSONL file of recorded exchanges

	// The rest matter only in record mode.
	Upstream  string
	Key       string
	BudgetUSD float64 // cap on the ledger's total, over all runs
	Ledger    string

	Normalize []*regexp.Regexp // app-specific volatile values
}

// Entry is one recorded exchange.
type Entry struct {
	Key       string          `json:"key"`
	Time      time.Time       `json:"time"`
	Model     string          `json:"model"`
	Stream    bool            `json:"stream,omitempty"`
	LatencyMS int64           `json:"latency_ms"`
	CostUSD   float64         `json:"cost_usd"`
	Usage     Usage           `json:"usage"`
	ToolCalls []ToolCall      `json:"tool_calls,omitempty"`
	Values    []string        `json:"values,omitempty"` // volatile request values, in placeholder order
	Request   json.RawMessage `json:"request"`
	Response  json.RawMessage `json:"response"`
}

type ToolCall struct {
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// Stats counts what one Proxy did.
type Stats struct {
	Forwarded, Cached, Missed int
	Cost                      nanoUSD
}

// Proxy holds the cassette and the spend cap shared by every run.
type Proxy struct {
	opts   Options
	ledger ledger
	budget nanoUSD
	client *http.Client

	mu       sync.Mutex
	entries  map[string]*Entry
	inflight map[string]chan struct{}
	stats    Stats
}

// Open loads the cassette and checks that the options can do their job.
func Open(o Options) (*Proxy, error) {
	if o.Mode != Record && o.Mode != Replay {
		return nil, fmt.Errorf("model mode must be %s or %s, not %q", Record, Replay, o.Mode)
	}
	if o.Cassette == "" {
		return nil, errors.New("no cassette path")
	}
	p := &Proxy{opts: o, entries: map[string]*Entry{}, inflight: map[string]chan struct{}{}}
	if err := p.load(); err != nil {
		return nil, err
	}
	if o.Mode == Replay {
		p.opts.Key = ""
		return p, nil
	}
	switch {
	case o.Key == "":
		return nil, errors.New("record mode needs an API key: set STUTTER_ANTHROPIC_KEY_FILE or ANTHROPIC_API_KEY")
	case !(o.BudgetUSD > 0):
		return nil, errors.New("record mode needs a spend cap: set STUTTER_BUDGET_USD or model.budget_usd")
	case o.Ledger == "":
		return nil, errors.New("record mode needs a spend ledger path")
	}
	if p.opts.Upstream == "" {
		p.opts.Upstream = DefaultUpstream
	}
	p.budget, p.ledger = fromDollars(o.BudgetUSD), ledger{o.Ledger}
	// A redirect would carry the key to another host.
	p.client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return p, nil
}

func (p *Proxy) load() error {
	b, err := os.ReadFile(p.opts.Cassette)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	lines := bytes.Split(b, []byte("\n"))
	for i, line := range lines[:len(lines)-1] { // an unfinished last line is skipped
		if len(line) == 0 {
			continue
		}
		var e Entry
		if err := json.Unmarshal(line, &e); err != nil {
			return fmt.Errorf("%s: line %d: %w", p.opts.Cassette, i+1, err)
		}
		if p.entries[e.Key] == nil {
			p.entries[e.Key] = &e
		}
	}
	return nil
}

func (p *Proxy) save(e *Entry) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if p.opts.Key != "" {
		b = bytes.ReplaceAll(b, []byte(p.opts.Key), []byte("[redacted]"))
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(p.opts.Cassette), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(p.opts.Cassette, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	// Other processes may share the cassette.
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	old, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	if err := dropFragment(f, old); err != nil {
		return err
	}
	line := append(b, '\n')
	if _, err := f.Write(line); err != nil {
		return err
	}
	p.entries[e.Key] = e
	return nil
}

// claim returns the recording for key, or makes the caller responsible for
// producing it, so that parallel runs pay for a request once. release must be
// called when entry is nil.
func (p *Proxy) claim(key string) (entry *Entry, release func()) {
	for {
		p.mu.Lock()
		if e := p.entries[key]; e != nil {
			p.mu.Unlock()
			return e, nil
		}
		wait, busy := p.inflight[key]
		if !busy {
			ch := make(chan struct{})
			p.inflight[key] = ch
			p.mu.Unlock()
			return nil, func() {
				p.mu.Lock()
				delete(p.inflight, key)
				p.mu.Unlock()
				close(ch)
			}
		}
		p.mu.Unlock()
		<-wait
	}
}

func (p *Proxy) count(f func(*Stats)) {
	p.mu.Lock()
	f(&p.stats)
	p.mu.Unlock()
}

// Summary says what was spent, in one line.
func (p *Proxy) Summary() string {
	p.mu.Lock()
	s := p.stats
	p.mu.Unlock()
	out := fmt.Sprintf("model (%s): %d replies from the cassette, %d forwarded, %d not recorded", p.opts.Mode, s.Cached, s.Forwarded, s.Missed)
	if p.opts.Mode == Replay {
		return out
	}
	out += fmt.Sprintf("; this process spent %s", s.Cost)
	sum, err := p.ledger.spent()
	if err != nil {
		return out + fmt.Sprintf("; the ledger total is unknown: %v", err)
	}
	return out + fmt.Sprintf("; ledger total %s of the %s cap", sum, p.budget)
}

// Session serves one run of the service under test.
type Session struct {
	URL   string // base URL to hand the service, without /v1
	p     *Proxy
	bands []Band
	srv   *http.Server

	mu     sync.Mutex
	calls  int
	misses int
	reason string
	err    error
	minted map[string]string
	// rewritten is set once a recorded reply holding thinking was served: its
	// thinking no longer matches the history the service sends back.
	rewritten bool
	issued    []ToolCall
	asked     []string
}

// Asked returns the match key of every request seen: equal keys are the same
// prompt.
func (s *Session) Asked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.asked...)
}

// Issued returns the tool calls of every reply served, in order.
func (s *Session) Issued() []ToolCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ToolCall(nil), s.issued...)
}

func (s *Session) issue(calls []ToolCall) {
	s.mu.Lock()
	s.issued = append(s.issued, calls...)
	s.mu.Unlock()
}

// Start listens on 127.0.0.1.
func (p *Proxy) Start(bands []Band) (*Session, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &Session{URL: "http://" + l.Addr().String(), p: p, bands: bands, minted: map[string]string{}}
	s.srv = &http.Server{Handler: s}
	go s.srv.Serve(l)
	return s, nil
}

// Close waits for requests in flight, so that a reply being paid for is
// recorded and settled.
func (s *Session) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), upstreamTimeout)
	defer cancel()
	if s.srv.Shutdown(ctx) != nil {
		s.note(errors.New("a model call was still running when the run ended"))
		s.srv.Close()
	}
}

// Report returns the requests seen, those with no recording (the run
// diverged), why the first one missed, and the first failure that leaves the
// run unjudgeable: a refusal or an upstream error.
func (s *Session) Report() (calls, misses int, reason string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls, s.misses, s.reason, s.err
}

// Minted returns the ids handed out, with the label the oracle compares them
// as.
func (s *Session) Minted() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]string{}
	for k, v := range s.minted {
		out[k] = v
	}
	return out
}

// note records a failure that leaves the run unjudgeable.
func (s *Session) note(err error) {
	s.mu.Lock()
	if s.err == nil {
		s.err = err
	}
	s.mu.Unlock()
}

func (s *Session) fail(w http.ResponseWriter, err error) {
	s.note(err)
	reject(w, err.Error())
}

// reject answers in the API's error shape with a status clients do not retry.
func reject(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	w.Write(raw(map[string]any{"type": "error", "error": map[string]any{"type": "invalid_request_error", "message": "stutter: " + msg}}))
}

func (s *Session) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" {
		s.fail(w, fmt.Errorf("%s %s is not supported: only POST /v1/messages is", r.Method, r.URL.Path))
		return
	}
	// Checked before the cassette, which does not record headers: a recorded
	// reply says nothing about the same request with a beta feature on.
	if beta := strings.Join(r.Header.Values("anthropic-beta"), ","); beta != "" {
		s.fail(w, fmt.Errorf("beta features (%s) are not supported: they have no known price", beta))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) {
		// The service died while sending, as under a crash fault: there is no
		// model call to judge, so the run keeps its verdict.
		reject(w, err.Error())
		return
	}
	if err != nil {
		s.fail(w, fmt.Errorf("unreadable request: %w", err))
		return
	}
	var req map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&req); err != nil {
		s.fail(w, fmt.Errorf("unreadable request: %w", err))
		return
	}
	stream, _ := req["stream"].(bool)
	key, values := matchKey(req, s.p.opts.Normalize, s.bands, time.Now())
	s.mu.Lock()
	s.asked = append(s.asked, key)
	s.mu.Unlock()
	entry, release := s.p.claim(key)
	if entry != nil {
		s.p.count(func(st *Stats) { st.Cached++ })
		s.serve(w, entry, values, stream)
		return
	}
	defer release()
	if s.p.opts.Mode == Replay {
		s.p.count(func(st *Stats) { st.Missed++ })
		why := describe(req)
		s.mu.Lock()
		if s.misses == 0 {
			s.reason = why
		}
		s.misses++
		s.mu.Unlock()
		reject(w, why)
		return
	}
	s.forward(w, r, body, req, key, values, stream)
}

func describe(req map[string]any) string {
	msgs, _ := req["messages"].([]any)
	last := ""
	if len(msgs) > 0 {
		b, _ := json.Marshal(msgs[len(msgs)-1])
		last = clip(string(b), 600)
	}
	return fmt.Sprintf("no recorded reply matches a request to %v with %d messages, the last %s", req["model"], len(msgs), last)
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

func newID(prefix string) string {
	b := make([]byte, 12)
	rand.Read(b)
	return prefix + "stutter" + hex.EncodeToString(b)
}

// ids returns the message id and the tool call ids of a reply.
func (s *Session) ids(message []byte) (msg string, calls []string, thinking bool) {
	var m struct {
		ID      string `json:"id"`
		Content []struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		} `json:"content"`
	}
	json.Unmarshal(message, &m)
	for _, b := range m.Content {
		switch b.Type {
		case "tool_use":
			calls = append(calls, b.ID)
		case "thinking", "redacted_thinking":
			thinking = true
		}
	}
	return m.ID, calls, thinking
}

func (s *Session) mint(msg string, calls []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if msg != "" {
		s.minted[msg] = "<model-message-id>"
	}
	for _, id := range calls {
		s.minted[id] = "<model-tool-call-id>"
	}
}

// escaped is s as it stands inside a JSON string.
func escaped(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode(s)
	return strings.TrimSuffix(strings.TrimPrefix(b.String(), `"`), "\"\n")
}

// serve answers from a recording, carrying this run's volatile values in
// place of the recorded ones and ids no earlier run has seen.
func (s *Session) serve(w http.ResponseWriter, e *Entry, values []string, stream bool) {
	repl := map[string]string{}
	for i, v := range e.Values {
		if i < len(values) {
			repl[escaped(v)] = escaped(values[i])
		}
	}
	msg, calls, thinking := s.ids(e.Response)
	newMsg := newID("msg_")
	if msg != "" {
		repl[msg] = newMsg
	}
	newCalls := make([]string, len(calls))
	for i, c := range calls {
		newCalls[i] = newID("toolu_")
		repl[c] = newCalls[i]
	}
	s.mint(newMsg, newCalls)
	s.issue(e.ToolCalls)
	if thinking {
		s.mu.Lock()
		s.rewritten = true
		s.mu.Unlock()
	}
	out := substitute(e.Response, repl)
	ct := "application/json"
	if stream {
		ev, err := events(out)
		if err != nil {
			s.fail(w, fmt.Errorf("unreadable recording: %w", err))
			return
		}
		out, ct = ev, "text/event-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Write(out)
}

// dropThinking removes every thinking block from the history, which the API
// allows; removing only some would not be.
func dropThinking(req map[string]any) []byte {
	msgs, _ := req["messages"].([]any)
	for _, m := range msgs {
		mm, _ := m.(map[string]any)
		blocks, ok := mm["content"].([]any)
		if !ok {
			continue
		}
		var kept []any
		for _, b := range blocks {
			bm, _ := b.(map[string]any)
			if t := bm["type"]; t != "thinking" && t != "redacted_thinking" {
				kept = append(kept, b)
			}
		}
		if len(kept) > 0 {
			mm["content"] = kept
		}
	}
	b, _ := json.Marshal(req)
	return b
}

var upstreamTimeout = 10 * time.Minute

// forward sends one request upstream under the cap, passes the reply through
// and records it. It does not stop when the service goes away: the call is
// being paid for either way.
func (s *Session) forward(w http.ResponseWriter, r *http.Request, body []byte, req map[string]any, key string, values []string, stream bool) {
	p := s.p
	original := body
	s.mu.Lock()
	rewritten := s.rewritten
	s.mu.Unlock()
	if rewritten {
		body = dropThinking(req)
	}
	est, err := worstCase(body, req)
	if err != nil {
		s.fail(w, fmt.Errorf("refused: %w", err))
		return
	}
	model, _ := req["model"].(string)
	id := newID("req_")
	if err := p.ledger.reserve(id, model, est.cost, p.budget); err != nil {
		s.fail(w, err)
		return
	}
	// Counted at the worst case unless a complete reply says otherwise.
	cost := est.cost
	defer func() { p.count(func(st *Stats) { st.Forwarded++; st.Cost += cost }) }()

	ctx, cancel := context.WithTimeout(context.Background(), upstreamTimeout)
	defer cancel()
	up, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(p.opts.Upstream, "/")+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		s.fail(w, err)
		return
	}
	version := r.Header.Get("anthropic-version")
	if version == "" {
		version = "2023-06-01"
	}
	up.Header.Set("Content-Type", "application/json")
	up.Header.Set("anthropic-version", version)
	up.Header.Set("x-api-key", p.opts.Key)
	start := time.Now()
	resp, err := p.client.Do(up)
	if err != nil {
		s.fail(w, fmt.Errorf("upstream: %w", err))
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		s.fail(w, fmt.Errorf("upstream HTTP %d: %s", resp.StatusCode, clip(strings.ReplaceAll(string(b), p.opts.Key, "[redacted]"), 500)))
		return
	}
	var message []byte
	if stream {
		w.Header().Set("Content-Type", "text/event-stream")
		var all bytes.Buffer
		in := bufio.NewReader(resp.Body)
		for {
			line, err := in.ReadBytes('\n')
			if len(line) > 0 {
				all.Write(line)
				w.Write(line) // the service may be gone; keep reading
				if len(bytes.TrimSpace(line)) == 0 {
					http.NewResponseController(w).Flush()
				}
			}
			if err != nil {
				break
			}
		}
		message, err = assemble(all.Bytes())
		if err != nil {
			s.note(fmt.Errorf("upstream reply: %w", err))
			return
		}
	} else {
		message, err = io.ReadAll(io.LimitReader(resp.Body, maxBody))
		if err != nil {
			s.fail(w, fmt.Errorf("upstream reply: %w", err))
			return
		}
	}
	var meta struct {
		Type    string `json:"type"`
		Usage   *Usage `json:"usage"`
		Content []struct {
			Type  string          `json:"type"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
	}
	if err := json.Unmarshal(message, &meta); err != nil || meta.Type != "message" || meta.Usage == nil || meta.Usage.Output <= 0 {
		err = errors.New("upstream reply is not a complete message with usage")
		if stream {
			s.note(err)
		} else {
			s.fail(w, err)
		}
		return
	}
	latency := time.Since(start)
	cost = est.actual(*meta.Usage)
	if err := p.ledger.settle(id, model, cost); err != nil {
		cost = est.cost // the reservation stands
		s.note(fmt.Errorf("spend ledger: %w", err))
	}
	e := &Entry{
		Key: key, Time: time.Now().UTC(), Model: model, Stream: stream, LatencyMS: latency.Milliseconds(),
		CostUSD: cost.dollars(), Usage: *meta.Usage, Values: values, Request: original, Response: message,
	}
	for _, b := range meta.Content {
		if b.Type == "tool_use" {
			e.ToolCalls = append(e.ToolCalls, ToolCall{b.Name, b.Input})
		}
	}
	msg, calls, _ := s.ids(message)
	s.mint(msg, calls)
	s.issue(e.ToolCalls)
	if err := p.save(e); err != nil {
		s.note(fmt.Errorf("cassette: %w", err))
	}
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		w.Write(message)
	}
}
