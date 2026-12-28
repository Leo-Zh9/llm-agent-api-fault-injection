package check_test

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/Leo-Zh9/stutter/internal/config"
	"github.com/Leo-Zh9/stutter/internal/trace"
)

// Every value a declared call requires is in what the user says, so that a
// model doing as asked, and nothing else, passes the checks.
func TestPromptsStateWhatTheChecksRequire(t *testing.T) {
	for _, name := range []string{"refund", "support", "inventory"} {
		cfg, err := config.Load(filepath.Join("..", "..", "targets", "miniagent", name+".stutter.json"))
		if err != nil {
			t.Fatal(err)
		}
		tr, err := trace.Read(cfg.Path(cfg.Trace))
		if err != nil {
			t.Fatal(err)
		}
		said := ""
		for _, e := range tr {
			var body struct{ Text string }
			json.Unmarshal(e.Body, &body)
			said += body.Text + "\n"
		}
		var need func(v any)
		need = func(v any) {
			switch x := v.(type) {
			case []any:
				for _, y := range x {
					need(y)
				}
			case map[string]any:
				for _, y := range x {
					need(y)
				}
			default:
				if !regexp.MustCompile(`\b` + regexp.QuoteMeta(fmt.Sprint(x)) + `\b`).MatchString(said) {
					t.Errorf("%s: a check needs %v, which no message states: %q", name, x, said)
				}
			}
		}
		for _, c := range cfg.Checks.Calls {
			need(c.Args)
		}
	}
}
