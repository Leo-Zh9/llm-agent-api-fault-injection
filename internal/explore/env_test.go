package explore_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Leo-Zh9/stutter/internal/check"
	"github.com/Leo-Zh9/stutter/internal/config"
	"github.com/Leo-Zh9/stutter/internal/explore"
	"github.com/Leo-Zh9/stutter/internal/replay"
	"github.com/Leo-Zh9/stutter/internal/testenv"
	"github.com/Leo-Zh9/stutter/internal/trace"
)

// STUTTER_ENV_FAST=1 (set in CI) shortens these tests: each seeded bug runs
// once instead of ten times, five of the six crash bugs are skipped (7 of 12
// bugs run), and the correct apps are crashed only on their last request, the
// one that answers the approval.
var fast = os.Getenv("STUTTER_ENV_FAST") == "1"

func trials() int {
	if fast {
		return 1
	}
	return 10
}

// envRunner prepares one environment of targets/miniagent for one variant.
// edit may change the config first (the scripted model's choices, say).
func envRunner(t *testing.T, name, bug string, edit func(*config.Config)) (*explore.Runner, *config.Config) {
	t.Helper()
	dir := filepath.Join(testenv.Root(), "targets", "miniagent")
	if _, err := os.Stat(filepath.Join(dir, ".venv", "bin", "python")); err != nil {
		if os.Getenv("STUTTER_REQUIRE_AGENT") == "1" {
			t.Fatal("targets/miniagent/.venv missing: run make miniagent")
		}
		t.Skip("targets/miniagent/.venv missing: run make miniagent")
	}
	env := testenv.Env(t)
	cfg, err := config.Load(filepath.Join(dir, name+".stutter.json"))
	if err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(cfg)
	}
	extra := []string{"BUG=" + bug}
	tpl := "tpl_env_" + name + "_" + strings.ReplaceAll(bug, "-", "_")
	if edit != nil {
		tpl += "_edit"
	}
	if err := cfg.PrepareTemplate(context.Background(), env, tpl, extra); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { env.Drop(context.Background(), tpl) })
	tr, err := trace.Read(cfg.Path(cfg.Trace))
	if err != nil {
		t.Fatal(err)
	}
	r := &explore.Runner{Cfg: cfg.Replay(env, tpl, extra), Trace: tr, Lanes: 6, Seed: 1}
	if err := r.CheckStable(context.Background()); err != nil {
		t.Fatal(err)
	}
	return r, cfg
}

// singles is every lost, concurrent and crash fault the trace admits.
func singles(t *testing.T, r *explore.Runner, cfg *config.Config) []replay.Fault {
	t.Helper()
	cs, err := r.CrashFaults(context.Background(), cfg.KeyHeader)
	if err != nil {
		t.Fatal(err)
	}
	sp := cfg.Space()
	sp.Pending = cs.Pending
	return append(replay.Faults(r.Trace, sp), cs.Faults...)
}

// Each environment's correct app breaks no check, in the fault-free run or
// under any single fault, and ends in the fault-free state.
func TestEnvironmentsCorrectPass(t *testing.T) {
	for _, name := range []string{"refund", "support", "inventory"} {
		t.Run(name, func(t *testing.T) {
			r, cfg := envRunner(t, name, "", nil)
			normal := r.Normal(replay.Full(r.Trace).Seqs)
			if len(normal.Violations) > 0 || len(normal.Deviations) > 0 {
				t.Fatalf("fault-free run: %+v", normal)
			}
			faults := singles(t, r, cfg)
			if fast {
				faults = slices.DeleteFunc(faults, func(f replay.Fault) bool {
					return f.Type == replay.Crash && f.Seq != len(r.Trace)-1
				})
			}
			outs := r.Parallel(len(faults), func(i int) explore.Outcome {
				return r.Check(context.Background(), replay.Full(r.Trace, faults[i]), int64(i))
			})
			for _, o := range outs {
				switch {
				case o.Err != "":
					t.Fatal(o.Err)
				case o.Diverged || !o.Fired:
					t.Errorf("%v did not fire (diverged=%v)", o.Schedule.Faults, o.Diverged)
				case o.Failed || len(o.Violations) > 0:
					t.Errorf("false alarm on %v: %v %v", o.Schedule.Faults, o.Violations, o.Diff)
				}
			}
		})
	}
}

// Each seeded bug is caught by a state check of its class in every one of
// ten runs. An empty fault means the fault-free run already shows it. A crash
// bug's commit number is found once by sweeping the request's commit points.
func TestEnvironmentsSeededBugsAreCaught(t *testing.T) {
	for _, c := range []struct {
		env, bug, class string
		fault           replay.FaultType
		seq             int
	}{
		{"refund", "approval-no-claim", check.Duplicate, replay.Concurrent, 1},
		{"refund", "claim-before-refund", check.Missing, replay.Crash, 1},
		{"refund", "receipt-after-refund", check.Lost, replay.Crash, 1},
		{"refund", "refund-order-total", check.Wrong, "", 0},
		{"support", "chat-no-dedupe", check.Duplicate, replay.Concurrent, 1},
		{"support", "done-before-run", check.Missing, replay.Crash, 0},
		{"support", "reject-ignored", check.Wrong, "", 0},
		{"support", "reject-not-recorded", check.Lost, "", 0},
		{"inventory", "ship-no-claim", check.Duplicate, replay.Concurrent, 1},
		{"inventory", "claim-before-ship", check.Missing, replay.Crash, 1},
		{"inventory", "stock-before-claim", check.Wrong, replay.Crash, 1},
		{"inventory", "receipt-after-ship", check.Lost, replay.Crash, 1},
	} {
		t.Run(c.env+"/"+c.bug, func(t *testing.T) {
			if fast && c.fault == replay.Crash && c.bug != "stock-before-claim" {
				t.Skip("STUTTER_ENV_FAST: crash sweep skipped")
			}
			ctx := context.Background()
			r, cfg := envRunner(t, c.env, c.bug, nil)
			full := replay.Full(r.Trace)
			has := func(vs []check.Violation, source string) bool {
				return slices.ContainsFunc(vs, func(v check.Violation) bool { return v.Class == c.class && v.Source == source })
			}
			var faults []replay.Fault
			source := check.FromApp
			switch c.fault {
			case replay.Concurrent:
				faults, source = []replay.Fault{{Type: c.fault, Seq: c.seq}}, check.FromFault
			case replay.Crash:
				source = check.FromFault
				var sweep []replay.Fault
				for _, f := range singles(t, r, cfg) {
					if f.Type == replay.Crash && f.Seq == c.seq {
						sweep = append(sweep, f)
					}
				}
				outs := r.Parallel(len(sweep), func(i int) explore.Outcome {
					return r.Check(ctx, replay.Full(r.Trace, sweep[i]), 1)
				})
				for i, o := range outs {
					if has(o.Violations, source) {
						faults = []replay.Fault{sweep[i]}
						break
					}
				}
				if faults == nil {
					t.Fatalf("no crash point of request %d shows %s: %+v", c.seq, c.class, outs)
				}
			}
			if faults != nil && len(r.Normal(full.Seqs).Violations) > 0 {
				t.Fatalf("the fault-free run already fails: %v", r.Normal(full.Seqs).Violations)
			}
			outs := r.Parallel(trials(), func(i int) explore.Outcome {
				if faults == nil {
					res := replay.Run(ctx, r.Cfg, r.Trace, full, int64(i))
					o := explore.Outcome{Violations: res.Report.Normal()}
					if res.Err != nil {
						o.Err = res.Err.Error()
					}
					return o
				}
				return r.Check(ctx, replay.Full(r.Trace, faults...), int64(i))
			})
			caught := 0
			for _, o := range outs {
				if has(o.Violations, source) {
					caught++
				} else {
					t.Logf("missed: %+v", o)
				}
			}
			if caught != trials() {
				t.Fatalf("%v caught %d of %d times", faults, caught, trials())
			}
		})
	}
}

// A model that asks for the wrong amount is a model failure, in the
// fault-free run and in a faulted one, not the application's.
func TestEnvironmentsModelFailureIsNamed(t *testing.T) {
	r, _ := envRunner(t, "refund", "", func(c *config.Config) {
		c.Script().Turns[1].Steps[1].ToolCalls[0].Args["amount_cents"] = 8800
	})
	full := replay.Full(r.Trace)
	normal := r.Normal(full.Seqs)
	o := r.Check(context.Background(), replay.Full(r.Trace, replay.Fault{Type: replay.Concurrent, Seq: 1}), 1)
	for _, vs := range [][]check.Violation{normal.Normal(), o.Violations} {
		if len(vs) != 1 || vs[0].Class != check.Wrong || vs[0].Source != check.FromModel {
			t.Fatalf("want one wrong state from the model, got %v (%v)", vs, normal.Deviations)
		}
	}
}
