package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Leo-Zh9/stutter/internal/agentstub"
	"github.com/Leo-Zh9/stutter/internal/modelproxy"
	"github.com/Leo-Zh9/stutter/internal/target"
)

func (c *Config) loadModel() error {
	m := c.Model
	if m.Script != "" {
		if m.Mode != "" || m.Cassette != "" {
			return errors.New("give either a script or a mode and cassette, not both")
		}
		sc, err := agentstub.Load(c.Path(m.Script))
		c.script = sc
		return err
	}
	if m.Mode == "" {
		return errors.New("needs a script, or a mode (record or replay) and a cassette")
	}
	o := modelproxy.Options{Mode: m.Mode, Cassette: c.Path(m.Cassette)}
	for _, s := range m.Normalize {
		re, err := regexp.Compile(s)
		if err != nil {
			return fmt.Errorf("normalize: %w", err)
		}
		o.Normalize = append(o.Normalize, re)
	}
	// Whatever the mode, the key is not for the service under test.
	target.Withhold(os.Getenv("ANTHROPIC_API_KEY"))
	if m.Mode == modelproxy.Record {
		// The upstream comes only from the operator: a target's config must
		// not be able to send the key elsewhere.
		o.Upstream = os.Getenv("STUTTER_ANTHROPIC_UPSTREAM")
		var err error
		if o.Key, err = anthropicKey(); err != nil {
			return err
		}
		target.Withhold(o.Key)
		o.BudgetUSD = m.BudgetUSD
		if v := os.Getenv("STUTTER_BUDGET_USD"); v != "" {
			b, err := strconv.ParseFloat(v, 64)
			if err != nil || !(b > 0) {
				return fmt.Errorf("STUTTER_BUDGET_USD=%q is not a positive amount", v)
			}
			if o.BudgetUSD <= 0 || b < o.BudgetUSD {
				o.BudgetUSD = b
			}
		}
		if o.Ledger = os.Getenv("STUTTER_SPEND_LEDGER"); o.Ledger == "" {
			// One ledger per user, so the cap holds across targets.
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			o.Ledger = filepath.Join(home, ".stutter", "spend.jsonl")
		}
	}
	p, err := modelproxy.Open(o)
	c.proxy = p
	return err
}

// anthropicKey reads the key from the file named by STUTTER_ANTHROPIC_KEY_FILE,
// else from ANTHROPIC_API_KEY.
func anthropicKey() (string, error) {
	path := os.Getenv("STUTTER_ANTHROPIC_KEY_FILE")
	if path == "" {
		return strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")), nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("STUTTER_ANTHROPIC_KEY_FILE: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

// ErrUncovered reports a run that asked something the script or recording does
// not have. Refusals and upstream errors are not wrapped in it.
var ErrUncovered = errors.New("model run not covered")

// UseModel replaces the config's model, such as a script with recorded Claude
// replies. The caller's mode stands: STUTTER_MODEL_MODE only overrides the
// mode written in a config file.
func (c *Config) UseModel(m Model) error {
	c.Model, c.script, c.proxy = &m, nil, nil
	return c.loadModel()
}

// Proxy is the Claude proxy, if the config uses one.
func (c *Config) Proxy() *modelproxy.Proxy { return c.proxy }

// StartModel serves the configured model for one run outside a replay, on a
// database cloned from template. done stops it and reports what went wrong.
func (c *Config) StartModel(template string) (url string, done func() error, err error) {
	switch {
	case c.script != nil:
		stub, err := agentstub.Start(c.script)
		if err != nil {
			return "", nil, err
		}
		return stub.URL, func() error {
			stub.Close()
			if n := stub.Misses(); n > 0 {
				return fmt.Errorf("%w: %d model calls left the script", ErrUncovered, n)
			}
			return nil
		}, nil
	case c.proxy != nil:
		s, err := c.proxy.Start(modelproxy.Bands(c.bands[template]))
		if err != nil {
			return "", nil, err
		}
		return s.URL, func() error {
			s.Close()
			_, n, why, err := s.Report()
			if err == nil && n > 0 {
				err = fmt.Errorf("%w: %d model calls had no recording: %s", ErrUncovered, n, why)
			}
			return err
		}, nil
	}
	return "", nil, errors.New("the config has no model")
}
