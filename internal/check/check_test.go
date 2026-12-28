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

func TestAttribution(t *testing.T) {
	v := Violation{Check: "c", Got: 2, Want: 1}
	r := Report{Violations: []Violation{v}, Deviations: []string{"x"}}
	got := r.Faulted([]Violation{v, {Check: "d"}})
	if s := []string{got[0].Source, got[1].Source}; !slices.Equal(s, []string{FromModel, FromFault}) {
		t.Errorf("sources %v", s)
	}
	r.Deviations = nil
	if r.Normal()[0].Source != FromApp {
		t.Errorf("want the application's, got %v", r.Normal())
	}
}
