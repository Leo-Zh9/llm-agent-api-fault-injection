package config

import (
	"path/filepath"
	"strings"
	"testing"
)

// STUTTER_MODEL_MODE overrides a config file's mode, never a mode a caller
// names: a replay study must not be able to spend.
func TestExplicitModelModeWins(t *testing.T) {
	t.Setenv("STUTTER_MODEL_MODE", "record")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test-not-a-real-key")
	c := &Config{base: t.TempDir()}
	if err := c.UseModel(Model{Mode: "replay", Cassette: filepath.Join(c.base, "c.jsonl"), BudgetUSD: 1}); err != nil {
		t.Fatal(err)
	}
	if got := c.Proxy().Summary(); !strings.HasPrefix(got, "model (replay)") {
		t.Fatal(got)
	}
}
