package hunt

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Leo-Zh9/stutter/internal/config"
	"github.com/Leo-Zh9/stutter/internal/pgenv"
	"github.com/Leo-Zh9/stutter/internal/replay"
	"github.com/Leo-Zh9/stutter/internal/trace"
)

// A service makes up new ids on every run, so repro.sh has to read them from
// its responses as the replayer does: in bodies, path
// segments and headers, and integers from a banded sequence.
func TestReproFollowsMintedIDs(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "stutter.json")
	os.WriteFile(cfgPath, []byte(`{"name":"t","start":["x"],"prepare":{"schema_file":"s.sql"}}`), 0o644)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	h := func(kv ...string) map[string]string {
		m := map[string]string{"Content-Type": "application/json"}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	tr := []trace.Entry{
		{Seq: 0, Kind: trace.API, Method: "POST", Path: "/login", Headers: h(), Body: []byte(`{"user":"ann","currency":"usd"}`),
			Status: 201, RespBody: []byte(`{"token":"tok-recorded","currency":"usd","user":"ann"}`)},
		{Seq: 1, Kind: trace.API, Method: "POST", Path: "/carts", Headers: h("Authorization", "Bearer tok-recorded"), Body: []byte(`{"user":"ann"}`),
			Status: 201, RespBody: []byte(`{"items":[],"owner":{"id":"usr_rec"},"id":"cart_rec","number":1000000000000,"tags":["tag_rec"]}`)},
		{Seq: 2, Kind: trace.API, Method: "POST", Path: "/carts/cart_rec/pay", Headers: h("Authorization", "Bearer tok-recorded", "Idempotency-Key", "k"),
			Body:   []byte(`{"cart":"cart_rec","number":1000000000000,"owner":"usr_rec","currency":"usd","tag":"tag_rec","amount":5}`),
			Status: 200, RespBody: []byte(`{"paid":true}`)},
	}
	bands := []pgenv.Band{{Seq: "carts_number", Start: 1_000_000_000_000, Width: 1_000_000_000_000}}
	out := filepath.Join(dir, "finding-1")
	s := replay.Schedule{Seqs: []int{0, 1, 2}, Faults: []replay.Fault{{Type: replay.Concurrent, Seq: 2}}}
	if err := WriteRepro(out, cfg, tr, s, bands); err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile(filepath.Join(out, "repro.sh"))
	if err != nil {
		t.Fatal(err)
	}
	// People paste the script into bug reports.
	if strings.Contains(string(script), "tok-recorded") {
		t.Errorf("repro.sh holds the recorded token:\n%s", script)
	}

	for _, shell := range []string{"sh", "dash"} {
		if _, err := exec.LookPath(shell); err != nil {
			continue
		}
		for _, mode := range []string{"clean", "faulted"} {
			var mu sync.Mutex
			var got []string
			// What this run's service makes up. The token needs escaping in
			// the sed that puts it in.
			const token, cart, user = `t&k|9/+=`, "cart_live", "usr_live"
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				mu.Lock()
				got = append(got, fmt.Sprintf("%s %s %s", r.URL.Path, r.Header.Get("Authorization"), b))
				mu.Unlock()
				switch r.URL.Path {
				case "/login":
					w.WriteHeader(201)
					fmt.Fprintf(w, `{"currency":"usd", "token": "%s", "user":"ann"}`, token)
				case "/carts":
					w.WriteHeader(201)
					// Laid out differently from the recording; same field order.
					fmt.Fprintf(w, "{\n  \"items\": [],\n  \"owner\": { \"id\": \"%s\" },\n  \"id\": \"%s\",\n  \"number\": 1000000000007,\n  \"tags\": [\"tag_live\"]\n}\n", user, cart)
				default:
					fmt.Fprint(w, `{"paid":true}`)
				}
			}))
			cmd := exec.Command(shell, filepath.Join(out, "repro.sh"), mode)
			cmd.Env = append(os.Environ(), "BASE_URL="+srv.URL, "TMPDIR="+t.TempDir())
			o, err := cmd.CombinedOutput()
			srv.Close()
			if err != nil {
				t.Fatalf("%s %s: %v\n%s", shell, mode, err, o)
			}
			pay := fmt.Sprintf(`/carts/%s/pay Bearer %s {"amount":5,"cart":"%s","currency":"usd","number":1000000000007,"owner":"%s","tag":"tag_rec"}`, cart, token, cart, user)
			want := []string{
				`/login  {"user":"ann","currency":"usd"}`,
				fmt.Sprintf(`/carts Bearer %s {"user":"ann"}`, token),
				pay,
			}
			if mode == "faulted" {
				for range duplicates {
					want = append(want, pay)
				}
			}
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("%s %s sent\n%s\nwant\n%s\nscript:\n%s", shell, mode, strings.Join(got, "\n"), strings.Join(want, "\n"), script)
			}
		}
	}
	// The values no script can read back are named.
	if !strings.Contains(string(script), "answer to 1.json") {
		t.Errorf("tag_rec is sent as recorded without a word:\n%s", script)
	}
}
