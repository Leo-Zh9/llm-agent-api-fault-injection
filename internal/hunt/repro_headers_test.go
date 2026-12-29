package hunt

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Leo-Zh9/stutter/internal/config"
	"github.com/Leo-Zh9/stutter/internal/replay"
	"github.com/Leo-Zh9/stutter/internal/trace"
)

// repro.sh must send what the replayer sends: the recorded headers, with the
// config's over them, and the body byte for byte.
func TestReproSendsReplayedHeaders(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "stutter.json")
	os.WriteFile(cfgPath, []byte(`{"name":"t","start":["x"],"prepare":{"schema_file":"s.sql"},"headers":{"authorization":"Bearer ${REPRO_TOKEN}"}}`), 0o644)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	form := []byte(`"a=1&b=two+words"`)
	tr := []trace.Entry{
		{Seq: 0, Kind: trace.API, Method: "POST", Path: "/topups", Body: form, BodyEncoding: "text", Headers: map[string]string{
			"Authorization": "Bearer stale", "Cookie": "sid=$HOME; t=\"q\"", "Idempotency-Key": "k-1", "Content-Type": "application/x-www-form-urlencoded"}},
		{Seq: 1, Kind: trace.API, Method: "POST", Path: "/plain", Headers: map[string]string{"Idempotency-Key": "k-2"}},
	}
	out := filepath.Join(dir, "finding-1")
	if err := WriteRepro(out, cfg, tr, replay.Schedule{Seqs: []int{0, 1}, Faults: []replay.Fault{{Type: replay.Lost, Seq: 0}}}, nil); err != nil {
		t.Fatal(err)
	}
	type got struct {
		h    http.Header
		body string
	}
	var reqs []got
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		reqs = append(reqs, got{r.Header, string(b)})
	}))
	defer srv.Close()
	cmd := exec.Command(filepath.Join(out, "repro.sh"), "faulted")
	cmd.Env = append(os.Environ(), "BASE_URL="+srv.URL, "REPRO_TOKEN=live")
	if o, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, o)
	}
	if len(reqs) != 3 {
		t.Fatalf("%d requests", len(reqs))
	}
	for k, want := range map[string]string{"Authorization": "Bearer live", "Cookie": "sid=$HOME; t=\"q\"",
		"Idempotency-Key": "k-1", "Content-Type": "application/x-www-form-urlencoded"} {
		if v := reqs[1].h.Values(k); len(v) != 1 || v[0] != want {
			t.Errorf("%s = %q, want %q", k, v, want)
		}
	}
	if reqs[1].body != "a=1&b=two+words" {
		t.Errorf("body %q", reqs[1].body)
	}
	if v, ok := reqs[2].h["Content-Type"]; ok {
		t.Errorf("a request recorded without Content-Type got %q", v)
	}
	// They hold credentials.
	for name, mode := range map[string]os.FileMode{".": 0o700, "repro.sh": 0o700, "0.json": 0o600, "0.headers": 0o600} {
		st, err := os.Stat(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != mode {
			t.Errorf("%s: mode %o, want %o", name, st.Mode().Perm(), mode)
		}
	}
}
