package hunt

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Leo-Zh9/stutter/internal/config"
	"github.com/Leo-Zh9/stutter/internal/replay"
	"github.com/Leo-Zh9/stutter/internal/trace"
)

// People paste repro.sh into bug reports and the GitHub Action uploads what is
// beside it, so credentials may only be in the files named for them. Nothing in
// a trace or a config may run as shell either.
func TestReproIsSafeToShare(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "stutter.json")
	os.WriteFile(cfgPath, []byte(`{"name":"t\ntouch pwned","start":["x"],"prepare":{"schema_file":"s.sql"},
		"webhooks":{"prefix":"/hook","signing":"stripe","secret":"whsec_$(touch pwned)"},
		"headers":{"X-Static":"static-secret","X-Env":"a`+"`touch pwned`"+`'\" ${REPRO_TOKEN}"}}`), 0o644)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	const id = "$(touch pwned)`touch$IFS''pwned`|&;\\n" // as JSON text; no space, or it is not an id
	tr := []trace.Entry{
		{Seq: 0, Kind: trace.API, Method: "POST", Path: "/login", Body: []byte(`{}`), Status: 200, RespBody: []byte(`{"token":"tok-recorded"}`)},
		{Seq: 1, Kind: trace.API, Method: "GET", Path: "/list?filter[a]={x,y}&api_key=url-secret&q=';touch${IFS}pwned;'", Status: 200,
			Headers: map[string]string{"Authorization": "Bearer tok-recorded", "Cookie": "sid=cookie-secret"}},
		{Seq: 2, Kind: trace.API, Method: "HEAD", Path: "/a/../b", Status: 200},
		{Seq: 3, Kind: trace.API, Method: "X;touch$IFS'pwned'", Path: "/", Status: 200},
		{Seq: 4, Kind: trace.Webhook, Method: "POST", Path: "/hook", Body: []byte(`{}`), Status: 200},
	}
	out := filepath.Join(dir, "finding-1")
	s := replay.Schedule{Seqs: []int{0, 1, 2, 4}, Faults: []replay.Fault{{Type: replay.Lost, Seq: 1}}}
	if err := WriteRepro(out, cfg, tr, s, nil); err != nil {
		t.Fatal(err)
	}
	files, _ := os.ReadDir(out)
	for _, f := range files {
		b, _ := os.ReadFile(filepath.Join(out, f.Name()))
		for _, secret := range []string{"whsec_", "static-secret", "tok-recorded", "cookie-secret", "url-secret"} {
			if strings.Contains(string(b), secret) && !strings.HasSuffix(f.Name(), private) {
				t.Errorf("%s holds %s", f.Name(), secret)
			}
		}
	}

	type got struct{ line, auth, cookie, env, static string }
	var reqs []got
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		reqs = append(reqs, got{r.Method + " " + r.RequestURI, r.Header.Get("Authorization"), r.Header.Get("Cookie"), r.Header.Get("X-Env"), r.Header.Get("X-Static")})
		if r.URL.Path == "/login" {
			io.WriteString(w, `{"token":"`+id+`"}`)
		}
	}))
	defer srv.Close()
	run := func() (string, error) {
		cmd := exec.Command(filepath.Join(out, "repro.sh"))
		cmd.Env = append(os.Environ(), "BASE_URL="+srv.URL, "REPRO_TOKEN=$(touch pwned)")
		o, err := cmd.CombinedOutput()
		return string(o), err
	}
	o, err := run()
	if err != nil {
		t.Fatalf("%v\n%s", err, o)
	}
	const list = "GET /list?filter[a]={x,y}&api_key=url-secret&q=';touch${IFS}pwned;'"
	var lines []string
	for _, r := range reqs {
		lines = append(lines, r.line)
	}
	want := []string{"POST /login", list, list, "HEAD /a/../b", "POST /hook"}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("sent\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	if r := reqs[1]; r.auth != "Bearer "+id || r.cookie != "sid=cookie-secret" || r.static != "static-secret" || r.env != "a`touch pwned`'\" $(touch pwned)" {
		t.Errorf("headers: %+v", r)
	}
	if hit, _ := filepath.Glob(filepath.Join(out, "pwned*")); len(hit) > 0 {
		t.Error("a recorded value ran as shell")
	}

	// A method is as free as a path in a trace someone else wrote.
	odd := filepath.Join(dir, "finding-2")
	if err := WriteRepro(odd, cfg, tr, replay.Schedule{Seqs: []int{3}}, nil); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(odd, "repro.sh"))
	cmd.Env = append(os.Environ(), "BASE_URL="+srv.URL, "REPRO_TOKEN=x")
	cmd.Run()
	if _, err := os.Stat(filepath.Join(odd, "pwned")); err == nil {
		t.Error("a recorded method ran as shell")
	}

	// Without the private files the script says what is missing.
	os.Remove(filepath.Join(out, "1"+private))
	if o, err := run(); err == nil || !strings.Contains(o, "1.credentials is missing") || !strings.Contains(o, "Cookie") {
		t.Errorf("err %v: %s", err, o)
	}
}

// The script travels without the report, so it has to say what it showed.
func TestReproSaysWhatItShowed(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "stutter.json")
	os.WriteFile(cfgPath, []byte(`{"name":"t","start":["x"],"prepare":{"schema_file":"s.sql"}}`), 0o644)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	tr := []trace.Entry{{Seq: 0, Kind: trace.API, Method: "POST", Path: "/pay", Status: 200}}
	script := func(f replay.Fault, note func(string)) string {
		if err := WriteRepro(dir, cfg, tr, replay.Schedule{Seqs: []int{0}, Faults: []replay.Fault{f}}, nil); err != nil {
			t.Fatal(err)
		}
		note(dir)
		b, _ := os.ReadFile(filepath.Join(dir, "repro.sh"))
		return string(b)
	}
	trials := func(hit int, failed bool) func(string) {
		return func(d string) {
			if err := NoteTrials(d, hit, 0, 10, failed); err != nil {
				t.Fatal(err)
			}
		}
	}
	race := replay.Fault{Type: replay.Concurrent, Seq: 0}
	for want, got := range map[string]string{
		"has not run this script":                  script(race, func(string) {}),
		"the final states differed 7 times":        script(race, trials(7, false)),
		"does not show the finding":                script(race, trials(0, false)),
		"failed to run to its end":                 script(race, trials(0, true)),
		"stutter check -fault 'crash(#0@commit1)'": script(replay.Fault{Type: replay.Crash, Seq: 0, K: 1}, func(string) {}),
	} {
		if !strings.Contains(got, want) {
			t.Errorf("script lacks %q:\n%s", want, got)
		}
	}
	md := Markdown(&Result{Findings: []Finding{{ID: 1, ReplayOf: 10, Replayed: 10, CurlRepro: 4, Minimal: replay.Schedule{Faults: []replay.Fault{race}}}}})
	if !strings.Contains(md, "31 duplicates at once where the replay sends one) in 4 of 10 trials") {
		t.Errorf("the report hides how repro.sh differs:\n%s", md)
	}
	if md := Markdown(&Result{ByType: map[string]*Tally{"concurrent": {Run: 3, NotFired: 3}}}); !strings.Contains(md, "This is not a pass") {
		t.Errorf("nothing fired, and the report does not say so:\n%s", md)
	}
}
