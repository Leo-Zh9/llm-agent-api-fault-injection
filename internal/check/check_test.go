package check

import (
	"slices"
	"testing"
)

func TestClassify(t *testing.T) {
	for _, c := range []struct {
		kind      string
		want, got int64
		class     string
	}{
		{Action, 1, 0, Missing}, {Action, 1, 2, Duplicate}, {Action, 0, 1, Wrong},
		{Record, 1, 0, Lost}, {Record, 1, 2, Duplicate}, {State, 8, 6, Wrong}, {State, 8, 10, Wrong},
	} {
		if got := classify(Assertion{Kind: c.kind, Want: c.want}, c.got); got != c.class {
			t.Errorf("%s want %d got %d: %s, not %s", c.kind, c.want, c.got, got, c.class)
		}
	}
}

func TestDeviations(t *testing.T) {
	s := Spec{ReadTools: []string{"look"}, Calls: []Call{{Name: "refund", Args: map[string]any{"amount": 20}}}}
	right := Call{Name: "refund", Args: map[string]any{"amount": float64(20), "why": "broken"}}
	if d := s.Deviations([]Call{{Name: "look"}, right}); d != nil {
		t.Errorf("correct calls: %v", d)
	}
	for name, calls := range map[string][]Call{
		"wrong argument": {{Name: "refund", Args: map[string]any{"amount": float64(88)}}},
		"wrong tool":     {{Name: "note"}},
		"none":           nil,
		"twice":          {right, right},
	} {
		if s.Deviations(calls) == nil {
			t.Errorf("%s: no deviation", name)
		}
	}
}

// The assertions of a refund: which of the model's arguments decide each.
func refundSpec() *Spec {
	return &Spec{
		State: []Assertion{
			{Name: "amount", DecidedBy: []string{"refund.amount"}},
			{Name: "receipt", DecidedBy: []string{"refund.order"}},
			{Name: "unapproved", DecidedBy: []string{}},
			{Name: "unannotated"},
		},
		ReadTools: []string{"look"},
		Calls:     []Call{{Name: "refund", Args: map[string]any{"order": 3, "amount": 20}}},
	}
}

func refund(order, amount float64) Call {
	return Call{Name: "refund", Args: map[string]any{"order": order, "amount": amount}}
}

func broken(names ...string) (out []Violation) {
	for _, n := range names {
		out = append(out, Violation{Check: n, Got: 1})
	}
	return out
}

func sources(vs []Violation) (out []string) {
	for _, v := range vs {
		out = append(out, v.Source)
	}
	return out
}

// A wrong argument takes the blame only for what that argument decides: an
// application bug next to it stays the application's.
func TestAttributionFaultFree(t *testing.T) {
	all := broken("amount", "receipt", "unapproved", "unannotated")
	got := sources(refundSpec().Report(all, []Call{refund(3, 88)}, nil).Normal())
	want := []string{FromModel, FromApp, FromApp, FromModelOrApp}
	if !slices.Equal(got, want) {
		t.Errorf("wrong amount: %v, want %v", got, want)
	}
	got = sources(refundSpec().Report(all, nil, nil).Normal())
	want = []string{FromModel, FromModel, FromApp, FromModelOrApp}
	if !slices.Equal(got, want) {
		t.Errorf("no call: %v, want %v", got, want)
	}
}

func TestAttributionFaulted(t *testing.T) {
	s := refundSpec()
	normal := s.Report(nil, []Call{refund(3, 20)}, []string{"a", "b"})
	all := broken("amount", "receipt", "unapproved")
	for name, c := range map[string]struct {
		made    []Call
		prompts []string
		want    []string
	}{
		"same calls":              {[]Call{refund(3, 20)}, []string{"a", "b"}, []string{FromFault, FromFault, FromFault}},
		"a re-run repeats a call": {[]Call{refund(3, 20), refund(3, 20)}, []string{"a", "b"}, []string{FromFault, FromFault, FromFault}},
		"a new wrong choice":      {[]Call{refund(3, 20), refund(3, 88)}, []string{"a", "c"}, []string{FromModel, FromFault, FromFault}},
		"declined when asked":     {nil, []string{"a", "c"}, []string{FromModelOrFault, FromModelOrFault, FromFault}},
		"never asked":             {nil, []string{"a"}, []string{FromFault, FromFault, FromFault}},
	} {
		if got := sources(normal.Faulted(s.Report(all, c.made, c.prompts))); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func TestDeviationsIgnoreListOrder(t *testing.T) {
	s := Spec{Calls: []Call{{Name: "ship", Args: map[string]any{"items": []any{"a", "b"}}}}}
	if d := s.Deviations([]Call{{Name: "ship", Args: map[string]any{"items": []any{"b", "a"}}}}); d != nil {
		t.Errorf("reordered items: %v", d)
	}
}

// A decided_by naming nothing declared would never blame the model.
func TestValidateDecidedBy(t *testing.T) {
	for by, ok := range map[string]bool{
		"refund": true, "refund.amount": true, "refund.amount_cents": false, "refunds": false, "look": false,
	} {
		s := refundSpec()
		for i := range s.State {
			s.State[i].Kind, s.State[i].SQL = Action, "SELECT 1"
		}
		s.State[0].DecidedBy = []string{by}
		if err := s.Validate(); (err == nil) != ok {
			t.Errorf("decided_by %q: %v", by, err)
		}
	}
}

func TestCallString(t *testing.T) {
	for want, c := range map[string]Call{
		"look{}":                {Name: "look"},
		`note{"text":"null"}`:   {Name: "note", Args: map[string]any{"text": "null"}},
		`refund{"reason":null}`: {Name: "refund", Args: map[string]any{"reason": nil}},
	} {
		if got := c.String(); got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
}
