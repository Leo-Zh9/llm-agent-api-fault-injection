package hunt

import (
	"context"
	"strings"
	"testing"

	"github.com/Leo-Zh9/stutter/internal/config"
	"github.com/Leo-Zh9/stutter/internal/explore"
	"github.com/Leo-Zh9/stutter/internal/trace"
)

// A trace with nothing a sender may repeat tests nothing, which is not a pass.
func TestTraceWithNothingToFaultIsAnError(t *testing.T) {
	r := &explore.Runner{Trace: []trace.Entry{{Seq: 0, Kind: trace.API, Method: "POST", Path: "/orders", Status: 201}}}
	_, err := Run(context.Background(), &config.Config{Name: "t"}, r, t.TempDir(), true, func(string) {})
	if err == nil || !strings.Contains(err.Error(), "idempotency_header") {
		t.Fatalf("got %v", err)
	}
}
