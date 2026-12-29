// Package check judges a final database state against what a target config
// declares it should be, and tells a model's wrong choice from a failure of
// the application around it. No model takes part in the judgement.
package check

import (
	"bytes"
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

// Sources of a violation. It is the model's only when a tool call differs
// from the declared ones in a way that decides the assertion (DecidedBy).
// Otherwise one the fault-free run already has is the application's, and one
// that only the faulted run has is the fault's. The two "or" sources are for
// cases the calls cannot settle.
const (
	FromModel        = "model"
	FromApp          = "application"
	FromFault        = "fault"
	FromModelOrApp   = "model or application"
	FromModelOrFault = "model or fault"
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
	// DecidedBy names what in the model's calls can make this assertion fail:
	// "tool", or "tool.argument" (a call left out or added always counts).
	// An empty list: no choice of the model's can. Absent: not known.
	DecidedBy []string `json:"decided_by"`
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

	spec    *Spec
	made    []Call
	prompts []string
}

// Report puts a run's violations together with what its model was asked
// (prompts names each distinct conversation) and which tools it called.
func (s *Spec) Report(vs []Violation, made []Call, prompts []string) Report {
	return Report{Violations: vs, Deviations: s.Deviations(made), spec: s, made: made, prompts: prompts}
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
		for _, by := range a.DecidedBy {
			if !s.declares(by) {
				return fmt.Errorf("assertion %q: decided_by %q is not a tool or argument of calls", a.Name, by)
			}
		}
	}
	return nil
}

// declares reports whether by, "tool" or "tool.argument", is in the declared
// calls. Nothing else is ever compared, so nothing else can take the blame.
func (s *Spec) declares(by string) bool {
	tool, arg, hasArg := strings.Cut(by, ".")
	return slices.ContainsFunc(s.Calls, func(c Call) bool {
		_, ok := c.Args[arg]
		return c.Name == tool && (ok || !hasArg)
	})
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

// deviation is one difference between the calls made and those declared. No
// args means the whole call was left out or added.
type deviation struct {
	tool string
	args []string
	text string
}

// match pairs made calls with declared ones and returns the declared calls
// left over and the made calls that fit none.
func (s *Spec) match(made []Call) (missing, extra []Call) {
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
		extra = append(extra, c)
	}
	for i, w := range s.Calls {
		if !used[i] {
			missing = append(missing, w)
		}
	}
	return missing, extra
}

// wrong is the deviation of a call that fits nothing declared: against a
// declared call of the same tool it names the arguments that differ.
func wrong(c Call, declared []Call) deviation {
	d := deviation{tool: c.Name, text: "unexpected call " + c.String()}
	for _, w := range declared {
		if w.Name != c.Name {
			continue
		}
		for k, v := range w.Args {
			if !reflect.DeepEqual(plain(c.Args[k]), plain(v)) {
				d.args = append(d.args, k)
			}
		}
		break
	}
	return d
}

func omitted(c Call) deviation { return deviation{tool: c.Name, text: "missing call " + c.String()} }

// differences is every deviation of one run's calls.
func (s *Spec) differences(made []Call) []deviation {
	if len(s.Calls) == 0 {
		return nil
	}
	missing, extra := s.match(made)
	var out []deviation
	paired := make([]bool, len(missing))
next:
	for _, c := range extra {
		for i, w := range missing {
			if !paired[i] && w.Name == c.Name { // one wrong call, not two deviations
				paired[i] = true
				out = append(out, wrong(c, []Call{w}))
				continue next
			}
		}
		out = append(out, wrong(c, nil)) // one call too many
	}
	for i, w := range missing {
		if !paired[i] {
			out = append(out, omitted(w))
		}
	}
	return out
}

// Deviations compares the tool calls a model made with the declared ones.
// With none declared, nothing is compared.
func (s *Spec) Deviations(made []Call) []string {
	var out []string
	for _, d := range s.differences(made) {
		out = append(out, d.text)
	}
	return out
}

func (c Call) String() string {
	if c.Args == nil {
		return c.Name + "{}"
	}
	b, _ := json.Marshal(c.Args)
	return c.Name + string(b)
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

// plain gives numbers from any decoder one type, and lists one order: the
// items of a shipment may be named in any.
func plain(v any) any {
	b, _ := json.Marshal(v)
	var out any
	json.Unmarshal(b, &out)
	if l, ok := out.([]any); ok {
		for i := range l {
			l[i] = plain(l[i])
		}
		slices.SortFunc(l, func(x, y any) int {
			a, _ := json.Marshal(x)
			b, _ := json.Marshal(y)
			return bytes.Compare(a, b)
		})
	}
	return out
}

// decides reports whether any of ds can have broken the named assertion, and
// whether that is known.
func (s *Spec) decides(assertion string, ds []deviation) (yes, known bool) {
	for _, a := range s.State {
		if a.Name != assertion {
			continue
		}
		if a.DecidedBy == nil {
			return len(ds) > 0, false
		}
		for _, d := range ds {
			for _, by := range a.DecidedBy {
				tool, arg, _ := strings.Cut(by, ".")
				if tool == d.tool && (arg == "" || len(d.args) == 0 || slices.Contains(d.args, arg)) {
					return true, true
				}
			}
		}
		return false, true
	}
	return len(ds) > 0, false
}

// Normal returns the fault-free run's violations with their source.
func (r Report) Normal() []Violation {
	out := slices.Clone(r.Violations)
	for i := range out {
		out[i].Source = FromApp
		if r.spec == nil {
			continue
		}
		switch yes, known := r.spec.decides(out[i].Check, r.spec.differences(r.made)); {
		case yes && known:
			out[i].Source = FromModel
		case yes:
			out[i].Source = FromModelOrApp
		}
	}
	return out
}

// Faulted attributes a faulted run's violations against the fault-free run r.
// A call repeated under a fault is what the app has to withstand, so only a
// call fitting nothing declared is a wrong choice there. A call left out may
// be the model declining a new prompt, or the fault keeping the run from ever
// asking: it counts as either only if the model was asked something new.
func (r Report) Faulted(run Report) []Violation {
	out := slices.Clone(run.Violations)
	var chosen, left []deviation
	if s := r.spec; s != nil && len(s.Calls) > 0 {
		for _, c := range run.made {
			declared := slices.ContainsFunc(s.Calls, func(w Call) bool { return w.Name == c.Name && covers(c.Args, w.Args) })
			before := slices.ContainsFunc(r.made, func(b Call) bool { return b.Name == c.Name && reflect.DeepEqual(plain(b.Args), plain(c.Args)) })
			if !declared && !before && !slices.Contains(s.ReadTools, c.Name) {
				chosen = append(chosen, wrong(c, s.Calls))
			}
		}
		asked := slices.ContainsFunc(run.prompts, func(p string) bool { return !slices.Contains(r.prompts, p) })
		if asked {
			was, _ := s.match(r.made)
			now, _ := s.match(run.made)
			for _, c := range now {
				if !slices.ContainsFunc(was, func(w Call) bool { return reflect.DeepEqual(w, c) }) {
					left = append(left, omitted(c))
				}
			}
		}
	}
	normal := r.Normal()
next:
	for i := range out {
		for _, n := range normal {
			if n.Check == out[i].Check && n.Got == out[i].Got {
				out[i].Source = n.Source
				continue next
			}
		}
		out[i].Source = FromFault
		if r.spec == nil {
			continue
		}
		if yes, known := r.spec.decides(out[i].Check, chosen); yes {
			out[i].Source = FromModel
			if !known {
				out[i].Source = FromModelOrFault
			}
		} else if yes, _ := r.spec.decides(out[i].Check, left); yes {
			out[i].Source = FromModelOrFault
		}
	}
	return out
}
