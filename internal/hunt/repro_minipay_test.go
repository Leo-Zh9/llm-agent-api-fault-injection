package hunt

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Leo-Zh9/stutter/internal/config"
	"github.com/Leo-Zh9/stutter/internal/replay"
	"github.com/Leo-Zh9/stutter/internal/testenv"
	"github.com/Leo-Zh9/stutter/internal/trace"
)

// minipay makes up its customer and charge ids, so a repro.sh that sends the
// recorded ones gets 404 everywhere and reproduces nothing. Each script here
// must reproduce on the buggy build and not on the fixed one.
func TestReproOnMinipay(t *testing.T) {
	env := testenv.Env(t)
	ctx := context.Background()
	dir := t.TempDir()
	bin := filepath.Join(dir, "minipay")
	if out, err := exec.Command("go", "build", "-o", bin, "../../targets/minipay").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	cfgPath := filepath.Join(dir, "stutter.json")
	b, _ := json.Marshal(map[string]any{
		"name": "minipay", "start": []string{bin}, "env": []string{"DATABASE_URL={DSN}", "ADDR={ADDR}"}, "health": "/healthz",
		"prepare":  map[string]any{"schema_cmd": []string{bin, "-schema"}},
		"webhooks": map[string]any{"prefix": "/webhooks"},
		"ignore":   []string{"idempotency_keys.request_hash"},
	})
	if err := os.WriteFile(cfgPath, b, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	tr, err := trace.Read("../../traces/minipay.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	tpl := cfg.TemplateName("repro")
	if err := cfg.PrepareTemplate(ctx, env, tpl, nil); err != nil {
		t.Fatal(err)
	}
	defer env.Drop(ctx, tpl)

	// Customer 0, a charge for it (8) and that charge's refund webhook (57):
	// the charge needs the customer's live id and the webhook the charge's.
	for bug, fault := range map[string]replay.Fault{
		"key-ignored":       {Type: replay.Lost, Seq: 8},
		"webhook-no-dedupe": {Type: replay.Lost, Seq: 57},
		// A race: the charge commits, then its key does.
		"key-after-commit": {Type: replay.Concurrent, Seq: 8},
	} {
		out := filepath.Join(dir, bug)
		if err := WriteRepro(out, cfg, tr, replay.Schedule{Seqs: []int{0, 8, 57}, Faults: []replay.Fault{fault}}, nil); err != nil {
			t.Fatal(err)
		}
		for variant, want := range map[string]int{bug: 3, "": 0} {
			hit, _, err := VerifyRepro(ctx, cfg, env, tpl, out, 3, []string{"BUG=" + variant})
			if err != nil {
				t.Fatal(err)
			}
			// The race is won most times, not every time.
			if hit != want && !(bug == "key-after-commit" && want > 0 && hit > 0) {
				t.Errorf("%s repro on BUG=%q: %d of 3, want %d", bug, variant, hit, want)
			}
		}
	}
}
