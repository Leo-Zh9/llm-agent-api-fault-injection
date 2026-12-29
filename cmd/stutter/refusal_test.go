package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Leo-Zh9/stutter/internal/config"
	"github.com/Leo-Zh9/stutter/internal/explore"
	"github.com/Leo-Zh9/stutter/internal/replay"
	"github.com/Leo-Zh9/stutter/internal/testenv"
	"github.com/Leo-Zh9/stutter/internal/trace"
)

// A refused model call must reach the caller from the two places that do not
// judge a run. Shrinking takes a run without a verdict for one that did not
// fire, so a hunt that ran out of budget would report its findings as not
// reproduced. A setup request can get the status it expects anyway.
func TestRefusalOutsideAFaultedRunIsReported(t *testing.T) {
	root := testenv.Root()
	if _, err := os.Stat(filepath.Join(root, "targets", "miniagent", ".venv", "bin", "python")); err != nil {
		if os.Getenv("STUTTER_REQUIRE_AGENT") == "1" {
			t.Fatal("targets/miniagent/.venv missing: run make miniagent")
		}
		t.Skip("targets/miniagent/.venv missing: run make miniagent")
	}
	env := testenv.Env(t)
	up := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("a request was sent past the cap") }))
	defer up.Close()
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "key")
	os.WriteFile(keyFile, []byte(fakeKey), 0o600)
	for k, v := range map[string]string{
		"STUTTER_MODEL_MODE": "record", "STUTTER_ANTHROPIC_KEY_FILE": keyFile, "STUTTER_ANTHROPIC_UPSTREAM": up.URL,
		"STUTTER_SPEND_LEDGER": filepath.Join(dir, "spend.jsonl"), "STUTTER_BUDGET_USD": "0.000001",
	} {
		t.Setenv(k, v)
	}
	cfg, err := config.Load(filepath.Join(root, "targets", "miniagent", "stutter.claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tpl := "tpl_test_refusal"
	if err := cfg.PrepareTemplate(ctx, env, tpl, nil); err != nil {
		t.Fatal(err)
	}
	chat := trace.Entry{Kind: trace.API, Method: "POST", Path: "/chat", Headers: map[string]string{"Content-Type": "application/json"}, Body: []byte(`{"thread_id":"t","message_id":"m","text":"hello"}`), Status: 200}
	tr := []trace.Entry{chat, chat} // shrinking tries the faulted one alone
	tr[1].Seq = 1
	r := &explore.Runner{Cfg: cfg.Replay(env, tpl, nil), Trace: tr, Lanes: 1}
	r.Shrink(ctx, replay.Full(tr, replay.Fault{Type: replay.Lost}), 1)
	if r.ModelErr() == nil {
		t.Fatal("the refusal was lost")
	}
	if r.ModelErr() != nil {
		t.Fatal("the refusal was reported twice")
	}

	cfg.Prepare.SetupRequests = []config.SetupRequest{{Method: "POST", Path: "/chat", Body: tr[0].Body, Expect: 500}}
	if err := cfg.PrepareTemplate(ctx, env, tpl, nil); err == nil || !strings.Contains(err.Error(), "spend cap") {
		t.Fatalf("setup: %v", err)
	}
}
