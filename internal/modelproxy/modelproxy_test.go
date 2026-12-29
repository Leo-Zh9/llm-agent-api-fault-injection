package modelproxy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testKey = "sk-ant-test-0000-not-a-real-key"

// fake answers like the Messages API: a thinking block and a tool call that
// echoes the first UUID it was sent.
type fake struct {
	calls  atomic.Int32
	status int
	cutOff bool
	seen   atomic.Value // last request body
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.seen.Store(string(body))
	n := f.calls.Add(1)
	if r.Header.Get("x-api-key") != testKey || r.Header.Get("Authorization") != "" {
		w.WriteHeader(401)
		return
	}
	if f.status != 0 {
		w.WriteHeader(f.status)
		fmt.Fprint(w, `{"type":"error","error":{"type":"overloaded_error","message":"busy"}}`)
		return
	}
	id := uuidRe.FindString(string(body))
	msg := fmt.Sprintf(`{"id":"msg_up%d","type":"message","role":"assistant","model":"claude-haiku-5-5","content":[{"type":"thinking","thinking":"","signature":"c2ln"},{"type":"text","text":"ok"},{"type":"tool_use","id":"toolu_up%d","name":"close","input":{"z":1,"ticket":%q}}],"stop_reason":"tool_use","stop_sequence":null,"usage":{"input_tokens":1000,"output_tokens":100,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}`, n, n, id)
	if !strings.Contains(string(body), `"stream":true`) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, msg)
		return
	}
	ev, err := events([]byte(msg))
	if err != nil {
		panic(err)
	}
	// message_start reports the input usage; message_delta the output.
	w.Header().Set("Content-Type", "text/event-stream")
	if f.cutOff {
		ev = ev[:bytes.Index(ev, []byte("event: message_delta"))]
	}
	w.Write(ev)
}

type setup struct {
	t    *testing.T
	f    *fake
	up   *httptest.Server
	opts Options
}

func newSetup(t *testing.T) *setup {
	f := &fake{}
	up := httptest.NewServer(f)
	t.Cleanup(up.Close)
	dir := t.TempDir()
	return &setup{t, f, up, Options{
		Mode: Record, Cassette: filepath.Join(dir, "cassette.jsonl"), Ledger: filepath.Join(dir, "spend.jsonl"),
		Upstream: up.URL, Key: testKey, BudgetUSD: 1,
	}}
}

func (s *setup) session(mode string) (*Proxy, *Session) {
	o := s.opts
	o.Mode = mode
	p, err := Open(o)
	if err != nil {
		s.t.Fatal(err)
	}
	return p, start(s.t, p)
}

func start(t *testing.T, p *Proxy) *Session {
	sess, err := p.Start(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sess.Close)
	return sess
}

func request(prompt string, stream bool) string {
	return fmt.Sprintf(`{"model":"claude-haiku-5-5","max_tokens":500,"stream":%v,"messages":[{"role":"user","content":%q}]}`, stream, prompt)
}

func post(t *testing.T, sess *Session, body string) (int, string) {
	req, _ := http.NewRequest("POST", sess.URL+"/v1/messages", strings.NewReader(body))
	req.Header.Set("x-api-key", "sk-stutter-placeholder")
	req.Header.Set("anthropic-version", "2023-06-01")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

var toolID = regexp.MustCompile(`toolu_[a-z0-9]+`)

const (
	uuidA = "11111111-2222-3333-4444-555555555555"
	uuidB = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
)

func ticket(id string, now time.Time) string {
	return "close ticket " + id + " opened " + now.UTC().Format(time.RFC3339)
}

func TestRecordThenReplayOffline(t *testing.T) {
	for _, stream := range []bool{false, true} {
		s := newSetup(t)
		_, rec := s.session(Record)
		code, live := post(t, rec, request(ticket(uuidA, time.Now()), stream))
		if code != 200 || !strings.Contains(live, uuidA) {
			t.Fatalf("stream=%v record: %d %s", stream, code, live)
		}
		rec.Close()
		if _, _, _, err := rec.Report(); err != nil {
			t.Fatal(err)
		}
		s.up.Close()
		s.opts.Key = ""
		p, a := s.session(Replay)
		b := start(t, p)
		// A later run has its own UUID and clock.
		prompt := request(ticket(uuidB, time.Now().Add(time.Minute)), stream)
		_, one := post(t, a, prompt)
		_, two := post(t, b, prompt)
		for _, out := range []string{one, two} {
			if !strings.Contains(out, uuidB) || strings.Contains(out, uuidA) {
				t.Fatalf("stream=%v: recorded values not replaced: %s", stream, out)
			}
		}
		ids := map[string]bool{"toolu_up1": true}
		for _, out := range []string{one, two} {
			id := toolID.FindString(out)
			if id == "" || ids[id] {
				t.Fatalf("stream=%v: tool id %q is not fresh: %s", stream, id, out)
			}
			ids[id] = true
			if a.Minted()[id] == "" && b.Minted()[id] == "" {
				t.Fatalf("tool id %q was not reported to the oracle", id)
			}
		}
		if stream {
			msg, err := assemble([]byte(one))
			if err != nil || !strings.Contains(string(msg), `"input":{"z":1,"ticket":"`+uuidB+`"}`) {
				t.Fatalf("replayed stream: %v %s", err, msg)
			}
		}
		if _, misses, _, err := a.Report(); misses != 0 || err != nil {
			t.Fatal(misses, err)
		}
		if s.f.calls.Load() != 1 {
			t.Fatal("replay called the upstream")
		}
	}
}

func TestChangedInputDiverges(t *testing.T) {
	s := newSetup(t)
	_, rec := s.session(Record)
	old := "2020-01-02T03:04:05Z"
	post(t, rec, request("order placed "+old, false))
	s.up.Close()
	for _, body := range []string{
		request("order placed 2021-01-02T03:04:05Z", false), // old timestamps are data
		request("cancel order placed "+old, false),
		strings.Replace(request("order placed "+old, false), "haiku-5-5", "sonnet-5-6", 1),
	} {
		_, rep := s.session(Replay)
		code, out := post(t, rep, body)
		_, misses, why, err := rep.Report()
		if code != 400 || misses != 1 || why == "" || err != nil {
			t.Fatalf("%s: %d %s misses=%d err=%v", body, code, out, misses, err)
		}
	}
}

// Ids from sequence bands and declared patterns are replaced; other numbers
// are not.
func TestNormalize(t *testing.T) {
	key := func(body string) string {
		var req map[string]any
		dec := json.NewDecoder(strings.NewReader(body))
		dec.UseNumber()
		if err := dec.Decode(&req); err != nil {
			t.Fatal(err)
		}
		k, _ := matchKey(req, []*regexp.Regexp{regexp.MustCompile(`pay_([a-z]+)`)}, []Band{{Start: 5_000_000, Width: 1000}}, time.Now())
		return k
	}
	body := func(id, pay, amount string) string {
		return `{"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"toolu_` + pay + `","name":"f","input":{"row":` + id + `}}]},` +
			`{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_` + pay + `","content":"row ` + id + ` pay_` + pay + ` amount ` + amount + `","cache_control":{"type":"ephemeral"}}]}]}`
	}
	if key(body("5000001", "abc", "40")) != key(body("5000002", "xyz", "40")) {
		t.Error("volatile values changed the key")
	}
	if key(body("5000001", "abc", "40")) == key(body("5000001", "abc", "41")) {
		t.Error("an amount did not change the key")
	}
	got := substitute([]byte(`{"a":12,"b":"$12.00 120 12"}`), map[string]string{"12": "99"})
	if string(got) != `{"a":99,"b":"$99.00 120 99"}` {
		t.Errorf("substitute: %s", got)
	}
}

func TestCapStopsSpendingAndPersists(t *testing.T) {
	s := newSetup(t)
	// Worst case here is about $0.0006; the reply costs $0.00015.
	s.opts.BudgetUSD = 0.0008
	_, rec := s.session(Record)
	if code, out := post(t, rec, request("one", false)); code != 200 {
		t.Fatal(code, out)
	}
	if code, out := post(t, rec, request("two", false)); code != 200 {
		t.Fatal(code, out)
	}
	// A new process on the same ledger sees what was spent.
	_, again := s.session(Record)
	var code int
	var out string
	for i := 0; i < 5; i++ {
		if code, out = post(t, again, request(fmt.Sprint("more ", i), false)); code != 200 {
			break
		}
	}
	if code != 400 || !strings.Contains(out, "spend cap") {
		t.Fatal(code, out)
	}
	before := s.f.calls.Load()
	post(t, again, request("after the cap", false))
	if s.f.calls.Load() != before {
		t.Fatal("a request was sent past the cap")
	}
	if _, _, _, err := again.Report(); err == nil {
		t.Fatal("a refusal must leave the run unjudged")
	}
	sum, err := ledger{s.opts.Ledger}.spent()
	if err != nil || sum > fromDollars(s.opts.BudgetUSD) {
		t.Fatal(sum, err)
	}
}

// Two proxies stand for two processes on one ledger. Failed replies are never
// settled, so what was sent is exactly what was reserved.
func TestCapHoldsAcrossParallelRuns(t *testing.T) {
	s := newSetup(t)
	s.f.status = 529
	s.opts.BudgetUSD = 0.005
	var wg sync.WaitGroup
	for i := range 2 {
		s.opts.Cassette = filepath.Join(t.TempDir(), "cassette.jsonl")
		_, sess := s.session(Record)
		for j := range 20 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				post(t, sess, request(fmt.Sprint(i, " ", j), false))
			}()
		}
	}
	wg.Wait()
	sum, err := ledger{s.opts.Ledger}.spent()
	if err != nil || sum > fromDollars(s.opts.BudgetUSD) {
		t.Fatal(sum, err)
	}
	b, _ := os.ReadFile(s.opts.Ledger)
	if sent := int(s.f.calls.Load()); sent == 0 || sent == 40 || sent != bytes.Count(b, []byte("\n")) {
		t.Fatalf("%d requests sent for %d reservations", sent, bytes.Count(b, []byte("\n")))
	}
}

func TestFailedAndCutOffRepliesStayCounted(t *testing.T) {
	for name, set := range map[string]func(*fake){
		"error":   func(f *fake) { f.status = 529 },
		"cut off": func(f *fake) { f.cutOff = true },
	} {
		s := newSetup(t)
		set(s.f)
		_, rec := s.session(Record)
		post(t, rec, request("hi", true))
		rec.Close()
		if _, _, _, err := rec.Report(); err == nil {
			t.Fatalf("%s: no error reported", name)
		}
		// Worst case includes all of max_tokens: 500 * $0.50 per million.
		sum, err := ledger{s.opts.Ledger}.spent()
		if err != nil || sum < 250_000 {
			t.Fatalf("%s: counted %s, %v", name, sum, err)
		}
		if b, _ := os.ReadFile(s.opts.Cassette); len(b) != 0 {
			t.Fatalf("%s: recorded a failed reply: %s", name, b)
		}
	}
}

func TestUnpriceableRequestsAreRefused(t *testing.T) {
	s := newSetup(t)
	for name, body := range map[string]string{
		"unknown model":  `{"model":"claude-next","max_tokens":5,"messages":[]}`,
		"no max_tokens":  `{"model":"claude-haiku-5-5","messages":[]}`,
		"fallbacks":      `{"model":"claude-haiku-5-5","max_tokens":5,"messages":[],"fallbacks":"default"}`,
		"server tool":    `{"model":"claude-haiku-5-5","max_tokens":5,"messages":[],"tools":[{"type":"web_search_20260318","name":"web_search"}]}`,
		"url image":      `{"model":"claude-haiku-5-5","max_tokens":5,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"url","url":"http://x"}}]}]}`,
		"tool reference": `{"model":"claude-haiku-5-5","max_tokens":5,"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":[{"type":"tool_reference","tool_name":"f"}]}]}]}`,
	} {
		_, rec := s.session(Record)
		if code, out := post(t, rec, body); code != 400 || !strings.Contains(out, "refused") {
			t.Errorf("%s: %d %s", name, code, out)
		}
	}
	if s.f.calls.Load() != 0 {
		t.Fatal("a refused request was sent")
	}
}

func TestPrices(t *testing.T) {
	u := Usage{Input: 1_000_000, Output: 1_000_000, CacheWrite: 1_000_000, CacheRead: 1_000_000}
	for model, want := range map[string]float64{"claude-sonnet-5-6": 2 + 10 + 2.5 + 0.1, "claude-haiku-5-5": 0.5 + 2.5 + 0.625 + 0.05} {
		if got := (estimate{price: prices[model]}).actual(u).dollars(); got != want {
			t.Errorf("%s: %v, want %v", model, got, want)
		}
	}
	small := (estimate{price: prices["claude-haiku-5-5"]}).actual(Usage{Input: 100_000, Output: 1000})
	if small.dollars() != 0.0105 {
		t.Error(small)
	}
}

func TestKeyIsNotRecorded(t *testing.T) {
	s := newSetup(t)
	_, rec := s.session(Record)
	// Even a service that somehow puts the key in a prompt.
	post(t, rec, request("my key is "+testKey, false))
	rec.Close()
	for _, path := range []string{s.opts.Cassette, s.opts.Ledger} {
		b, err := os.ReadFile(path)
		if err != nil || bytes.Contains(b, []byte(testKey)) || bytes.Contains(b, []byte("placeholder")) {
			t.Fatalf("%s: %v %s", path, err, b)
		}
	}
}

// A run that was answered from the cassette no longer matches the history its
// thinking blocks were made for, so they are left out of what is forwarded.
func TestThinkingIsDroppedAfterACachedReply(t *testing.T) {
	s := newSetup(t)
	_, rec := s.session(Record)
	post(t, rec, request("first", false))
	_, next := s.session(Record)
	post(t, next, request("first", false)) // from the cassette
	post(t, next, `{"model":"claude-haiku-5-5","max_tokens":500,"messages":[{"role":"user","content":"first"},{"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"c2ln"},{"type":"text","text":"ok"}]},{"role":"user","content":"second"}]}`)
	sent := s.f.seen.Load().(string)
	if strings.Contains(sent, "signature") || !strings.Contains(sent, "second") {
		t.Fatal(sent)
	}
}

func TestUnfinishedLedgerLineIsDropped(t *testing.T) {
	l := ledger{filepath.Join(t.TempDir(), "spend.jsonl")}
	if err := os.WriteFile(l.path, []byte(`{"kind":"res`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if err := l.reserve(id, "claude-haiku-5-5", 5, 100); err != nil {
			t.Fatal(err)
		}
	}
	if sum, err := l.spent(); err != nil || sum != 10 {
		t.Fatalf("spent %v, %v", sum, err)
	}
}

// A crash fault kills the service while it is still sending. That is no model
// call, and must not leave the run without a verdict.
func TestHalfSentRequestIsNotAnError(t *testing.T) {
	s := newSetup(t)
	_, sess := s.session(Replay)
	c, err := net.Dial("tcp", strings.TrimPrefix(sess.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(c, "POST /v1/messages HTTP/1.1\r\nHost: x\r\nContent-Length: 100\r\n\r\n{\"model\":")
	time.Sleep(100 * time.Millisecond)
	c.Close()
	sess.Close()
	if _, misses, _, err := sess.Report(); err != nil || misses != 0 {
		t.Fatalf("misses %d, err %v", misses, err)
	}
}

// Any other failure to read a request is the harness's problem, not a crash.
func TestMalformedRequestIsAnError(t *testing.T) {
	s := newSetup(t)
	_, sess := s.session(Replay)
	c, err := net.Dial("tcp", strings.TrimPrefix(sess.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprint(c, "POST /v1/messages HTTP/1.1\r\nHost: x\r\nConnection: close\r\nTransfer-Encoding: chunked\r\n\r\nnot a chunk\r\n")
	io.ReadAll(c)
	if _, _, _, err := sess.Report(); err == nil {
		t.Fatal("no error reported")
	}
}

// The cassette does not record headers, so a beta request must not be answered
// with a reply recorded without the beta.
func TestBetaRequestIsRefusedEvenWhenRecorded(t *testing.T) {
	s := newSetup(t)
	_, sess := s.session(Record)
	post(t, sess, request("hi", false))
	req, _ := http.NewRequest("POST", sess.URL+"/v1/messages", strings.NewReader(request("hi", false)))
	req.Header.Set("anthropic-beta", "some-beta")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if _, _, _, err := sess.Report(); resp.StatusCode != 400 || err == nil {
		t.Fatal(resp.StatusCode, err)
	}
}

func TestStreamRoundTripKeepsStopDetails(t *testing.T) {
	msg := `{"id":"m","type":"message","content":[],"stop_reason":"refusal","stop_sequence":null,"stop_details":{"type":"refusal","category":"cyber"},"usage":{"input_tokens":5,"output_tokens":2}}`
	ev, err := events([]byte(msg))
	if err != nil {
		t.Fatal(err)
	}
	_, last, _ := strings.Cut(string(ev), "event: message_delta")
	if !strings.Contains(last, `"category":"cyber"`) {
		t.Fatalf("message_delta has no stop_details: %s", ev)
	}
	if got, err := assemble(ev); err != nil || !strings.Contains(string(got), `"category":"cyber"`) {
		t.Fatal(string(got), err)
	}
}

func TestMalformedStreamIsAnError(t *testing.T) {
	start := "data: {\"type\":\"message_start\",\"message\":{\"type\":\"message\",\"usage\":{\"input_tokens\":1}}}\n\n"
	for name, stream := range map[string]string{
		"no block": start + "data: {\"type\":\"content_block_start\",\"index\":0}\n\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"x\"}}\n\n",
		"no usage": "data: {\"type\":\"message_start\",\"message\":{\"usage\":null}}\n\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":1}}\n\n",
	} {
		if _, err := assemble([]byte(stream)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
