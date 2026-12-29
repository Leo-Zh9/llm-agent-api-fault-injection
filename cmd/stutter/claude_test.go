package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Leo-Zh9/stutter/internal/agentstub"
	"github.com/Leo-Zh9/stutter/internal/testenv"
)

const fakeKey = "sk-ant-test-end-to-end-not-a-real-key"

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	Signature string          `json:"signature,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
}

func blocks(raw json.RawMessage) []block {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []block{{Type: "text", Text: s}}
	}
	var b []block
	json.Unmarshal(raw, &b)
	return b
}

// fakeClaude follows miniagent's model script over the Messages API: a
// thinking block, then the next tool call or the final text.
type fakeClaude struct {
	script *agentstub.Script
	calls  atomic.Int32
}

func (f *fakeClaude) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Stream   bool `json:"stream"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	body, _ := io.ReadAll(r.Body)
	if r.Header.Get("x-api-key") != fakeKey || json.Unmarshal(body, &req) != nil {
		http.Error(w, "bad request", 401)
		return
	}
	n := f.calls.Add(1)
	var turn *agentstub.Turn
	step, results := 0, []string{}
	for _, m := range req.Messages {
		for _, b := range blocks(m.Content) {
			if m.Role == "user" && b.Type == "text" {
				for i := range f.script.Turns {
					if strings.Contains(b.Text, f.script.Turns[i].User) {
						turn, step, results = &f.script.Turns[i], 0, nil
					}
				}
			}
			if b.Type == "tool_result" {
				for _, c := range blocks(b.Content) {
					results = append(results, c.Text)
				}
			}
		}
		if m.Role == "assistant" && turn != nil {
			step++
		}
	}
	if turn == nil || step >= len(turn.Steps) {
		http.Error(w, "not in the script", 400)
		return
	}
	content := []block{{Type: "thinking", Signature: "c2lnbmF0dXJl"}}
	stop := "end_turn"
	if s := turn.Steps[step]; len(s.ToolCalls) == 0 {
		content = append(content, block{Type: "text", Text: s.Content})
	} else {
		stop = "tool_use"
		for i, c := range s.ToolCalls {
			for k, v := range c.Args {
				if _, ref := v.(map[string]any); ref { // the order's total
					var order map[string]any
					json.Unmarshal([]byte(results[0]), &order)
					c.Args = map[string]any{"order_id": c.Args["order_id"], k: order["total_cents"]}
				}
			}
			in, _ := json.Marshal(c.Args)
			content = append(content, block{Type: "tool_use", ID: fmt.Sprintf("toolu_fake%d_%d", n, i), Name: c.Name, Input: in})
		}
	}
	msg := map[string]any{
		"id": fmt.Sprintf("msg_fake%d", n), "type": "message", "role": "assistant", "model": "claude-haiku-5-5",
		"content": content, "stop_reason": stop, "stop_sequence": nil,
		"usage": map[string]any{"input_tokens": 700, "output_tokens": 60},
	}
	if !req.Stream {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(msg)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	emit := func(typ string, v map[string]any) {
		v["type"] = typ
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", typ, b)
	}
	start := map[string]any{}
	for k, v := range msg {
		start[k] = v
	}
	start["content"], start["stop_reason"] = []any{}, nil
	start["usage"] = map[string]any{"input_tokens": 700, "output_tokens": 1}
	emit("message_start", map[string]any{"message": start})
	for i, b := range content {
		var open, delta map[string]any
		switch b.Type {
		case "thinking":
			open = map[string]any{"type": "thinking", "thinking": "", "signature": ""}
			delta = map[string]any{"type": "signature_delta", "signature": b.Signature}
		case "text":
			open = map[string]any{"type": "text", "text": ""}
			delta = map[string]any{"type": "text_delta", "text": b.Text}
		case "tool_use":
			open = map[string]any{"type": "tool_use", "id": b.ID, "name": b.Name, "input": map[string]any{}}
			delta = map[string]any{"type": "input_json_delta", "partial_json": string(b.Input)}
		}
		emit("content_block_start", map[string]any{"index": i, "content_block": open})
		emit("content_block_delta", map[string]any{"index": i, "delta": delta})
		emit("content_block_stop", map[string]any{"index": i})
	}
	emit("message_delta", map[string]any{"delta": map[string]any{"stop_reason": stop}, "usage": map[string]any{"output_tokens": 60}})
	emit("message_stop", map[string]any{})
}

// miniagent talks to Claude through the proxy: recorded once against a fake
// upstream, then faulted with no upstream and no key.
func TestMiniagentRecordThenReplayClaude(t *testing.T) {
	root := testenv.Root()
	app := filepath.Join(root, "targets", "miniagent")
	python := filepath.Join(app, ".venv", "bin", "python")
	if _, err := os.Stat(python); err != nil {
		if os.Getenv("STUTTER_REQUIRE_AGENT") == "1" {
			t.Fatal("targets/miniagent/.venv missing: run make miniagent")
		}
		t.Skip("targets/miniagent/.venv missing: run make miniagent")
	}
	testenv.Env(t) // skips without PostgreSQL
	bin := filepath.Join(t.TempDir(), "stutter")
	build := exec.Command("go", "build", "-o", bin, ".")
	if gobin := os.Getenv("GO"); gobin != "" {
		build.Path = gobin
	}
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	script, err := agentstub.Load(filepath.Join(app, "model.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, stream := range []string{"0", "1"} {
		t.Run("stream="+stream, func(t *testing.T) {
			dir := t.TempDir()
			var cfg map[string]any
			b, err := os.ReadFile(filepath.Join(app, "stutter.claude.json"))
			if err != nil || json.Unmarshal(b, &cfg) != nil {
				t.Fatal("stutter.claude.json", err)
			}
			cfg["dir"] = app
			cfg["start"] = []string{python, "app.py", "--port", "{PORT}"}
			cfg["env"] = append(cfg["env"].([]any), "MINIAGENT_CLAUDE_STREAM="+stream)
			cfg["prepare"].(map[string]any)["migrate_cmd"] = []string{python, "app.py", "--migrate"}
			cfg["trace"] = filepath.Join(dir, "trace.jsonl")
			path := filepath.Join(dir, "stutter.json")
			write := func(cassette string) {
				cfg["model"].(map[string]any)["cassette"] = filepath.Join(dir, cassette)
				b, _ := json.Marshal(cfg)
				os.WriteFile(path, b, 0o600)
			}
			write("cassette.jsonl")
			keyFile := filepath.Join(dir, "key")
			os.WriteFile(keyFile, []byte(fakeKey+"\n"), 0o600)
			fake := &fakeClaude{script: script}
			up := httptest.NewServer(fake)
			defer up.Close()

			run := func(env []string, args ...string) (int, string) {
				cmd := exec.Command(bin, args...)
				cmd.Dir = root
				for _, kv := range os.Environ() {
					if !strings.HasPrefix(kv, "ANTHROPIC_") && !strings.HasPrefix(kv, "STUTTER_ANTHROPIC") {
						cmd.Env = append(cmd.Env, kv)
					}
				}
				cmd.Env = append(cmd.Env, env...)
				out, err := cmd.CombinedOutput()
				if _, exited := err.(*exec.ExitError); err != nil && !exited {
					t.Fatal(err)
				}
				return cmd.ProcessState.ExitCode(), string(out)
			}
			record := []string{
				"STUTTER_MODEL_MODE=record", "STUTTER_ANTHROPIC_KEY_FILE=" + keyFile, "STUTTER_ANTHROPIC_UPSTREAM=" + up.URL,
				"STUTTER_SPEND_LEDGER=" + filepath.Join(dir, "spend.jsonl"), "STUTTER_BUDGET_USD=1",
			}
			workload := []string{"record", "-config", path, "--", python, filepath.Join(app, "workload.py"), "{proxy}"}
			before := int32(0)
			code, out := run(record, workload...)
			if code != 0 || fake.calls.Load() == before {
				t.Fatalf("record: exit %d\n%s", code, out)
			}

			check := func(env []string, variant, fault string, wantCode int, want string) {
				args := []string{"check", "-config", path, "-fault", fault}
				if variant != "" {
					args = append(args, "-env", variant)
				}
				code, out := run(env, args...)
				if code != wantCode || !strings.Contains(out, want) {
					t.Errorf("%s %s: exit %d, want %d and %q\n%s", variant, fault, code, wantCode, want, out)
				}
			}
			const (
				passes   = "fired=true diverged=false failed=false"
				diverged = "diverged=true failed=false"
			)
			if stream == "1" { // the streamed recording replays
				up.Close()
				check(nil, "", "lost(#0)", 0, passes)
				return
			}

			// A cap too small for one request stops the run before it is sent.
			write("capped.jsonl")
			before = fake.calls.Load()
			code, out = run(append(record, "STUTTER_BUDGET_USD=0.000001"), workload...)
			if code != 2 || !strings.Contains(out, "spend cap") || fake.calls.Load() != before {
				t.Fatalf("cap: exit %d, %d calls\n%s", code, fake.calls.Load()-before, out)
			}
			write("cassette.jsonl")

			// A second approval is told "already handled", which the model
			// was never asked about: offline that run has no verdict. Record
			// mode asks once, and the same check is then offline too.
			check(nil, "", "concurrent(#1)", 0, diverged)
			check(record, "", "concurrent(#1)", 0, passes)
			up.Close()
			check(nil, "", "concurrent(#1)", 0, passes)
			check(nil, "", "lost(#0),crash(#4@commit2)", 0, passes)
			check(nil, "BUG=approval-no-claim", "concurrent(#1)", 1, "fired=true diverged=false failed=true")
			// Another model was never recorded.
			check(nil, "MINIAGENT_CLAUDE_MODEL=claude-sonnet-5-6", "lost(#0)", 2, "diverged from the model")

			for _, name := range []string{"cassette.jsonl", "spend.jsonl", "trace.jsonl"} {
				b, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil || len(b) == 0 || strings.Contains(string(b), fakeKey) {
					t.Errorf("%s: %v, or it holds the key", name, err)
				}
			}
		})
	}
}
