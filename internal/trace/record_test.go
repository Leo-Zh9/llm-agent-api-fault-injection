package trace

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// record sends one request through a recorder and returns what it kept.
func record(t *testing.T, rec func(*url.URL) *Recorder, req func(base string) *http.Request) Entry {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{}`))
	}))
	defer up.Close()
	u, _ := url.Parse(up.URL)
	r := rec(u)
	px := httptest.NewServer(r)
	defer px.Close()
	resp, err := http.DefaultClient.Do(req(px.URL))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return r.Entries()[0]
}

func TestRecorderKeepsRequestHeaders(t *testing.T) {
	e := record(t, func(u *url.URL) *Recorder { return NewRecorder(u, "/hooks", "X-Static") },
		func(base string) *http.Request {
			req, _ := http.NewRequest("POST", base+"/orders", strings.NewReader(`{}`))
			for k, v := range map[string]string{
				"Authorization": "Bearer test-token", "Cookie": "sid=abc", "Idempotency-Key": "k1",
				"X-Tenant-Id": "acme", "Accept-Encoding": "br", "Stripe-Signature": "t=1,v1=00",
				"X-Static": "from-config", "Connection": "X-Hop", "X-Hop": "1",
			} {
				req.Header.Set(k, v)
			}
			return req
		})
	for k, v := range map[string]string{"Authorization": "Bearer test-token", "Cookie": "sid=abc", "Idempotency-Key": "k1", "X-Tenant-Id": "acme"} {
		if e.Headers[k] != v {
			t.Errorf("%s = %q, want %q", k, e.Headers[k], v)
		}
	}
	// Transport headers, a signature that expires, and a header the config
	// supplies at replay time stay out of the trace.
	for _, k := range []string{"Accept-Encoding", "Stripe-Signature", "X-Static", "Connection", "X-Hop", "Content-Length"} {
		if v, ok := e.Headers[k]; ok {
			t.Errorf("%s = %q was recorded", k, v)
		}
	}
}

func TestWriteIsOwnerOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.jsonl")
	if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Write(path, []Entry{{Method: "POST", Path: "/"}}); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if m := st.Mode().Perm(); m != 0o600 {
		t.Fatalf("mode %o, want 600", m)
	}
	if es, err := Read(path); err != nil || len(es) != 1 {
		t.Fatalf("read back %v %v", es, err)
	}
}
