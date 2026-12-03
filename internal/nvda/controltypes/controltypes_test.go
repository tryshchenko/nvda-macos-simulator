package controltypes

import (
	"slices"
	"testing"

	"nvda-web/internal/nvda/config"
)

// Ported from NVDA tests/unit/test_controlTypes.py.

func TestLabels(t *testing.T) {
	for r := range roleNames {
		if r.Label() == "" {
			t.Errorf("role %v has no label", r)
		}
	}
	for s := range stateNames {
		if s == StateHasAriaDetails || s == StateIndeterminate {
			continue
		}
		if s.Label() == "" || s.NegativeLabel() == "" {
			t.Errorf("state %v has no label", s)
		}
	}
}

func TestProcessStates(t *testing.T) {
	cfg := config.Default()
	states := Of(StateFocusable, StateInvalidEntry, StateFocused, StateRequired)
	if got, want := positive(cfg, RoleCheckbox, states, ReasonFocus, states), Of(StateInvalidEntry, StateRequired); got != want {
		t.Errorf("positive = %v, want %v", got.Names(), want.Names())
	}
	if got, want := negative(RoleCheckbox, states, ReasonFocus, 0), Of(StateChecked); got != want {
		t.Errorf("negative = %v, want %v", got.Names(), want.Names())
	}
}

func TestMergedStatesOutput(t *testing.T) {
	cfg := config.Default()
	base := Of(StateFocusable, StateFocused, StateSelected, StateSelectable)
	for _, tc := range []struct {
		states States
		want   string
	}{
		{base.With(StateChecked), "checked"},
		{base, "not checked"},
	} {
		got := ProcessAndLabelStates(cfg, RoleCheckbox, tc.states, ReasonFocus, tc.states, 0)
		if !slices.Equal(got, []string{tc.want}) {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

// Values are part of NVDA's compatibility contract; a shifted table would go unnoticed otherwise.
func TestUpstreamValues(t *testing.T) {
	if RoleSwitch != 158 || RoleLandmark != 149 || StateOn != 1<<46 {
		t.Error("generated values do not match upstream")
	}
}
