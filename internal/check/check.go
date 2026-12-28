// Package check judges a final database state against what a target config
// declares it should be, and tells a model's wrong choice from a failure of
// the application around it. No model takes part in the judgement.
package check

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Kinds of assertion: what the queried number counts.
const (
	Action = "action" // rows an action writes
	Record = "record" // approvals and receipts
	State  = "state"  // any other value, such as a stock level
)

// Classes of violation.
const (
	Missing   = "missing action"
	Duplicate = "duplicate action"
	Wrong     = "wrong state"
	Lost      = "lost approval or receipt"
)

// Sources of a violation. A violation the fault-free run already has is the
// model's when its tool calls differ from the declared ones, and the
// application's otherwise. One that only the faulted run has is the fault's.
const (
	FromModel = "model"
	FromApp   = "application"
	FromFault = "fault"
)

// Spec is a config's "checks".
type Spec struct {
	State []Assertion `json:"state"`
	// Calls are the tool calls a correct model makes in the fault-free run.
	// Args names only the arguments that matter; others are free.
	Calls []Call `json:"calls,omitempty"`
	// ReadTools change nothing, so calls to them are not compared.
	ReadTools []string `json:"read_tools,omitempty"`
}

// Assertion is a query returning one integer, and the value it must have.
type Assertion struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	SQL  string `json:"sql"`
	Want int64  `json:"want"`
}

type Call struct {
	Name string         `json:"name"`
	Args map[string]any `json:"args,omitempty"`
}

type Violation struct {
	Check  string `json:"check"`
	Class  string `json:"class"`
	Got    int64  `json:"got"`
	Want   int64  `json:"want"`
	Source string `json:"source,omitempty"`
}

func (v Violation) String() string {
	s := fmt.Sprintf("%s: %s (got %d, want %d)", v.Class, v.Check, v.Got, v.Want)
	if v.Source != "" {
		s += ", " + v.Source + " failure"
	}
	return s
}

// Report is the verdict on one run.
type Report struct {
	Violations []Violation `json:"violations,omitempty"`
	// Deviations lists how the model's tool calls differ from Spec.Calls.
	Deviations []string `json:"model_deviations,omitempty"`
}

func (s *Spec) Validate() error {
	if len(s.State) == 0 {
		return errors.New("needs at least one state assertion")
	}
	seen := map[string]bool{}
	for _, a := range s.State {
		if a.Name == "" || a.SQL == "" || seen[a.Name] {
			return fmt.Errorf("assertion %q needs a unique name and a query", a.Name)
		}
		seen[a.Name] = true
		if a.Kind != Action && a.Kind != Record && a.Kind != State {
			return fmt.Errorf("assertion %q: kind must be %s, %s or %s", a.Name, Action, Record, State)
		}
	}
	return nil
}

func classify(a Assertion, got int64) string {
	switch {
	case a.Kind == State:
		return Wrong
	case got < a.Want && a.Kind == Record:
		return Lost
	case got < a.Want:
		return Missing
	case a.Want == 0: // something that must never happen did
		return Wrong
	}
	return Duplicate
}

// Evaluate runs the assertions in order and returns those that do not hold.
func (s *Spec) Evaluate(ctx context.Context, conn *pgx.Conn) ([]Violation, error) {
	var out []Violation
	for _, a := range s.State {
		var got int64
		if err := conn.QueryRow(ctx, a.SQL).Scan(&got); err != nil {
			return nil, fmt.Errorf("check %q: %w", a.Name, err)
		}
		if got != a.Want {
			out = append(out, Violation{Check: a.Name, Class: classify(a, got), Got: got, Want: a.Want})
		}
	}
	return out, nil
}

// Deviations compares the tool calls a model made with the declared ones.
// With none declared, nothing is compared.
func (s *Spec) Deviations(made []Call) []string {
	if len(s.Calls) == 0 {
		return nil
	}
	var out []string
	used := make([]bool, len(s.Calls))
next:
	for _, c := range made {
		if slices.Contains(s.ReadTools, c.Name) {
			continue
		}
		for i, w := range s.Calls {
			if !used[i] && w.Name == c.Name && covers(c.Args, w.Args) {
				used[i] = true
				continue next
			}
		}
		out = append(out, "unexpected call "+c.String())
	}
	for i, w := range s.Calls {
		if !used[i] {
			out = append(out, "missing call "+w.String())
		}
	}
	return out
}

func (c Call) String() string {
	b, _ := json.Marshal(c.Args)
	return c.Name + strings.ReplaceAll(string(b), "null", "{}")
}

// covers: got has every argument want names, with the same value.
func covers(got, want map[string]any) bool {
	for k, w := range want {
		if !reflect.DeepEqual(plain(got[k]), plain(w)) {
			return false
		}
	}
	return true
}

// plain gives numbers from any decoder one type.
func plain(v any) any {
	b, _ := json.Marshal(v)
	var out any
	json.Unmarshal(b, &out)
	return out
}

// Source says whose the fault-free run's violations are.
func (r Report) Source() string {
	if len(r.Deviations) > 0 {
		return FromModel
	}
	return FromApp
}

// Normal returns the fault-free run's violations with their source.
func (r Report) Normal() []Violation {
	out := slices.Clone(r.Violations)
	for i := range out {
		out[i].Source = r.Source()
	}
	return out
}

// Faulted attributes a faulted run's violations against the fault-free run.
func (r Report) Faulted(vs []Violation) []Violation {
	out := slices.Clone(vs)
	for i := range out {
		out[i].Source = FromFault
		for _, n := range r.Violations {
			if n.Check == out[i].Check && n.Got == out[i].Got {
				out[i].Source = r.Source()
			}
		}
	}
	return out
}
