package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Leo-Zh9/stutter/internal/config"
	"github.com/Leo-Zh9/stutter/internal/hunt"
	"github.com/Leo-Zh9/stutter/internal/pgenv"
	"github.com/Leo-Zh9/stutter/internal/testenv"
)

// The whole path a new user takes, with the installed binary run from their
// own project directory: record a service behind a token, hunt its bug, use
// the repro script, fix, hunt again.
func TestFromAnotherDirectory(t *testing.T) {
	env := testenv.Env(t)
	ctx := context.Background()
	project := t.TempDir()
	bin := t.TempDir()
	for name, pkg := range map[string]string{"stutter": ".", "wallet": "./testdata/wallet"} {
		if out, err := exec.Command("go", "build", "-o", filepath.Join(bin, name), pkg).CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", name, err, out)
		}
	}
	// The server under test, named the way a user would name it.
	server := os.Getenv(pgenv.URLVar)
	if server == "" {
		server = env.SocketURL("postgres")
		t.Setenv(pgenv.URLVar, server)
	}
	write := func(name, body string, mode os.FileMode) {
		if err := os.WriteFile(filepath.Join(project, name), []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("schema.sql", "CREATE TABLE wallets (id text PRIMARY KEY, balance int NOT NULL); CREATE TABLE keys (key text PRIMARY KEY);", 0o644)
	write("seed.sql", "INSERT INTO wallets VALUES ('alice', 0), ('bob', 0);", 0o644)
	write("stutter.json", `{"name":"wallet","start":["`+filepath.Join(bin, "wallet")+`","-port","{PORT}"],
		"env":["DB_DSN={DSN}","DB_URL={DATABASE_URL}","DB_SOCKET={DATABASE_URL_SOCKET}","DB_NOSCHEME={DATABASE_SOCKET_NOSCHEME}","DB_USE=url"],
		"health":"/healthz","holds":true,"prepare":{"schema_file":"schema.sql","seed_file":"seed.sql"},"trace":"trace.jsonl"}`, 0o644)
	write("workload.sh", `set -e
for who in alice bob; do
  curl -sf -X POST "$1/wallets/$who/topups" -H 'Authorization: Bearer test-token' -H "Idempotency-Key: k-$who" -d '{"amount":5}'
done
`, 0o755)
	stutter := func(want int, args ...string) string {
		t.Helper()
		cmd := exec.Command(filepath.Join(bin, "stutter"), args...)
		cmd.Dir = project
		out, err := cmd.CombinedOutput()
		code := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		if code != want {
			t.Fatalf("stutter %v: exit %d, want %d\n%s", args, code, want, out)
		}
		return string(out)
	}
	stutter(0, "record", "--", "sh", "workload.sh", "{proxy}")

	log := stutter(1, "hunt", "-env", "BUG=1")
	if strings.Contains(log, "test-token") {
		t.Errorf("the hunt printed the recorded token:\n%s", log)
	}
	filepath.WalkDir(filepath.Join(project, "hunt"), func(p string, d os.DirEntry, err error) error {
		if b, err := os.ReadFile(p); err == nil && strings.Contains(string(b), "test-token") && !strings.HasSuffix(p, ".credentials") {
			t.Errorf("%s holds the recorded token", p)
		}
		return nil
	})
	var res hunt.Result
	b, err := os.ReadFile(filepath.Join(project, "hunt", "results.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &res); err != nil {
		t.Fatal(err)
	}
	for _, fault := range []string{"concurrent", "concurrent@commit", "crash"} {
		if x := res.ByType[fault]; x == nil || x.Failed == 0 {
			t.Errorf("%s found nothing: %+v", fault, x)
		}
	}
	repro := ""
	for _, f := range res.Findings {
		if f.Minimal.HasConcurrent() {
			repro = filepath.Join(project, "hunt", f.Dir)
			if f.CurlRepro != f.ReplayOf {
				t.Errorf("repro.sh reproduced %d of %d", f.CurlRepro, f.ReplayOf)
			}
			break
		}
	}
	if repro == "" {
		t.Fatal("no concurrent finding")
	}
	cfg, err := config.Load(filepath.Join(project, "stutter.json"))
	if err != nil {
		t.Fatal(err)
	}
	tpl := cfg.TemplateName("e2e")
	if err := cfg.PrepareTemplate(ctx, env, tpl, nil); err != nil {
		t.Fatal(err)
	}
	defer env.Drop(ctx, tpl)
	for bug, want := range map[string]int{"1": 3, "0": 0} {
		hit, _, err := hunt.VerifyRepro(ctx, cfg, env, tpl, repro, 3, []string{"BUG=" + bug})
		if err != nil {
			t.Fatal(err)
		}
		if hit != want {
			t.Errorf("BUG=%s: repro.sh reproduced %d of 3, want %d", bug, hit, want)
		}
	}

	// No verdict is not a pass.
	if out := stutter(2, "check", "-fault", "crash(#0@commit99)"); !strings.Contains(out, "not a pass") {
		t.Errorf("a fault that never fired: %s", out)
	}
	stutter(2, "check")
	stutter(0, "check", "-fault", "lost(#0)")

	stutter(0, "hunt")
	if left, _ := filepath.Glob(filepath.Join(project, "hunt", "finding-*")); len(left) > 0 {
		t.Errorf("findings of the earlier run are still there: %v", left)
	}

	// A service that writes to some other database passes every fault.
	other := "r_e2e_other"
	if err := env.CreateTemplate(ctx, other, "CREATE TABLE wallets (id text PRIMARY KEY, balance int NOT NULL); CREATE TABLE keys (key text PRIMARY KEY);"); err != nil {
		t.Fatal(err)
	}
	defer env.Drop(ctx, other)
	conf, err := os.ReadFile(filepath.Join(project, "stutter.json"))
	if err != nil {
		t.Fatal(err)
	}
	write("other.json", strings.ReplaceAll(string(conf), "{DATABASE_URL}", env.URL(other)), 0o644)
	for _, cmd := range []string{"hunt", "explore"} {
		if out := stutter(2, cmd, "-config", "other.json"); !strings.Contains(out, "changed nothing in the database") {
			t.Errorf("%s of a service on another database: %s", cmd, out)
		}
	}

	tr, err := os.ReadFile(filepath.Join(project, "trace.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	write("trace.jsonl", strings.ReplaceAll(string(tr), "test-token", "expired-token"), 0o600)
	if out := stutter(2, "hunt"); !strings.Contains(out, "recorded 201, got 401") {
		t.Errorf("a refused replay: %s", out)
	}
}
