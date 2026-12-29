package hunt

import (
	"strings"
	"testing"

	"github.com/Leo-Zh9/stutter/internal/replay"
)

func TestReportForCrashFinding(t *testing.T) {
	md := Markdown(&Result{Target: "t", Findings: []Finding{{ID: 1, Replayed: 10, ReplayOf: 10, CurlRepro: -1, Dir: "finding-1",
		Minimal: replay.Schedule{Seqs: []int{0}, Faults: []replay.Fault{{Type: replay.Crash, Seq: 0, K: 1}}}}}})
	if strings.Contains(md, "-1 of 10") || strings.Contains(md, "-1 =") {
		t.Fatalf("a placeholder count reached the report:\n%s", md)
	}
	for _, want := range []string{"Reproduced in 10 of 10 fresh replays", "repro.sh cannot reproduce", "stutter check -fault 'crash(#0@commit1)'"} {
		if !strings.Contains(md, want) {
			t.Errorf("report lacks %q:\n%s", want, md)
		}
	}
}
