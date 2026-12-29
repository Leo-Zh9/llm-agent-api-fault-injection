package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/Leo-Zh9/stutter/internal/check"
	"github.com/Leo-Zh9/stutter/internal/oracle"
	"github.com/Leo-Zh9/stutter/internal/replay"
)

// A faulted run is never correct without a fault-free state to match.
func TestJudgeNeedsABaseline(t *testing.T) {
	x := replay.Result{Completed: true, Canon: &oracle.Canon{}}
	for name, base := range map[string]replay.Result{
		"error":    {Err: errors.New("boom")},
		"diverged": {ModelMisses: 1},
	} {
		if got := judge("lost", "lost(#0)", x, base).Verdict; got != noBaseline {
			t.Errorf("%s baseline: %q", name, got)
		}
	}
	if got := judge("lost", "lost(#0)", x, x).Verdict; got != correct {
		t.Errorf("matching a good baseline: %q", got)
	}
}

// A schedule that never fired, or that some trial did not judge, says nothing
// about reproducibility.
func TestStableNeedsAVerdictInEveryTrial(t *testing.T) {
	good := run{Verdict: correct}.sig()
	bad := run{Verdict: incorrect, Violations: []check.Violation{{Check: "one refund", Got: 2}}}.sig()
	none := run{Verdict: notFired}.sig()
	same, all := stable(map[string][]string{
		"always correct":  {good, good, good},
		"always the same": {bad, bad, bad},
		"changes":         {good, bad, good},
		"never fires":     {none, none, none},
		"missing once":    {good, good},
	}, 3)
	if same != 2 || all != 5 {
		t.Errorf("%d of %d stable, want 2 of 5", same, all)
	}
}

// Results are written while the study runs, and say so.
func TestReportSaysWhenIncomplete(t *testing.T) {
	r := &Results{Mode: "record", Model: liveModel, Trials: 10}
	r.Usage = []Usage{{Task: "refund", Variant: "correct", Trial: 1, CostUSD: 0.01, Unfaulted: []string{"crash(#1)"}}}
	got := report(r)
	for _, want := range []string{"**Incomplete:**", "refund correct trial 1: crash(#1)", "| none correct |"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	r.Complete = true
	if strings.Contains(report(r), "Incomplete") {
		t.Error("a complete study is reported as incomplete")
	}
}
