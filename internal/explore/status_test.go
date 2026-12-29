package explore

import (
	"strings"
	"testing"

	"github.com/Leo-Zh9/stutter/internal/replay"
	"github.com/Leo-Zh9/stutter/internal/trace"
)

// A replay the service refuses would leave every faulted run equal to the
// baseline, so it must stop the hunt.
func TestStatusMismatchStops(t *testing.T) {
	r := &Runner{Trace: []trace.Entry{
		{Seq: 0, Kind: trace.API, Method: "POST", Path: "/topups", Status: 201},
		{Seq: 1, Kind: trace.Webhook, Method: "POST", Path: "/hooks", Status: 200},
	}}
	same := replay.Result{Status: map[int]int{0: 201, 1: 200}}
	if err := r.checkStatuses(same); err != nil {
		t.Fatal(err)
	}
	err := r.checkStatuses(replay.Result{Status: map[int]int{0: 401, 1: 200}})
	if err == nil {
		t.Fatal("a 201 replayed as 401 passed")
	}
	for _, want := range []string{"#0 POST /topups: recorded 201, got 401", `"headers"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message lacks %q:\n%v", want, err)
		}
	}
	err = r.checkStatuses(replay.Result{Status: map[int]int{0: 201, 1: 400}})
	if err == nil || !strings.Contains(err.Error(), "webhooks.signing") {
		t.Errorf("a refused delivery should name webhooks.signing: %v", err)
	}
	r.AllowStatusChanges = true
	if err := r.checkStatuses(replay.Result{Status: map[int]int{0: 401}}); err != nil {
		t.Fatal(err)
	}
}

// A recording the service refused replays with the same refusals and changes
// nothing under any fault.
func TestRefusedRecordingIsNotTestable(t *testing.T) {
	r := &Runner{Trace: []trace.Entry{
		{Seq: 0, Kind: trace.API, Method: "GET", Path: "/health", Status: 200},
		{Seq: 1, Kind: trace.Webhook, Method: "POST", Path: "/hooks", Status: 401},
	}}
	if err := r.Testable(); err == nil || !strings.Contains(err.Error(), "record again") {
		t.Fatalf("got %v", err)
	}
	r.Trace = append(r.Trace, trace.Entry{Seq: 2, Kind: trace.Webhook, Method: "POST", Path: "/hooks", Status: 200})
	if err := r.Testable(); err != nil {
		t.Fatal(err)
	}
}
