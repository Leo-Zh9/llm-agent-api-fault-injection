package main

import (
	"errors"
	"testing"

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
