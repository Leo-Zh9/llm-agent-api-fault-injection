package replay

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Leo-Zh9/stutter/internal/trace"
)

func TestReorderNote(t *testing.T) {
	hook := func(seq int, body string) trace.Entry {
		return trace.Entry{Seq: seq, Kind: trace.Webhook, Body: json.RawMessage(body)}
	}
	tr := []trace.Entry{hook(0, `{"wallet":"bob"}`), hook(1, `{"wallet":"bob"}`)}
	note := ReorderNote(tr, Space{})
	for _, want := range []string{"2 of 2 webhook deliveries (#0, #1)", "set webhooks.object_path"} {
		if !strings.Contains(note, want) {
			t.Errorf("note %q lacks %q", note, want)
		}
	}
	if n := ReorderNote(tr, Space{WebhookObject: "wallet"}); n != "" {
		t.Errorf("grouped by object_path, yet %q", n)
	}
	if n := ReorderNote(tr, Space{WebhookObject: "walet"}); !strings.Contains(n, `no string at webhooks.object_path "walet"`) {
		t.Errorf("a path that matches nothing: %q", n)
	}
	if n := ReorderNote(tr[:1], Space{}); n != "" {
		t.Errorf("one delivery has no order to change: %q", n)
	}
}
