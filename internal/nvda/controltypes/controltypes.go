// Package controltypes ports NVDA's normalised roles and states, and the rules
// for which states are worth announcing.
//
// Ported from NVDA source/controlTypes/.
package controltypes

import (
	"math/bits"
	"strings"

	"nvda-web/internal/nvda/config"
)

// Label is the English text NVDA speaks for the role.
func (r Role) Label() string { return roleLabels[r] }

// String is the upstream enum member name.
func (r Role) String() string { return roleNames[r] }

// Clickable reports whether a role is self-evidently clickable.
func (r Role) Clickable() bool { return clickableRoles[r] }

// SilentOnFocus reports whether the role is dropped when other text identifies the object.
func (r Role) SilentOnFocus() bool { return silentRolesOnFocus[r] }

// SilentValue reports whether the value of this role is never spoken.
func (r Role) SilentValue() bool { return silentValuesForRoles[r] }

// Label is the English text NVDA speaks for the state.
func (s State) Label() string { return stateLabels[s] }

// NegativeLabel is spoken when the absence of the state is meaningful.
func (s State) NegativeLabel() string {
	if l, ok := negativeStateLabels[s]; ok {
		return l
	}
	return "not " + s.Label()
}

// String is the upstream enum member name.
func (s State) String() string { return stateNames[s] }

// States is a set of states. A bit set sorts in the order upstream speaks them.
type States uint64

// Of builds a set.
func Of(states ...State) States {
	var out States
	for _, s := range states {
		out |= States(s)
	}
	return out
}

func (s States) Has(st State) bool          { return s&States(st) != 0 }
func (s States) With(st ...State) States    { return s | Of(st...) }
func (s States) Without(st ...State) States { return s &^ Of(st...) }

// List returns the members in ascending value order.
func (s States) List() []State {
	out := make([]State, 0, bits.OnesCount64(uint64(s)))
	for v := uint64(s); v != 0; v &= v - 1 {
		out = append(out, State(v&-v))
	}
	return out
}

// Names returns the members' upstream names in lower case, for structured output.
func (s States) Names() []string {
	var out []string
	for _, st := range s.List() {
		out = append(out, strings.ToLower(st.String()))
	}
	return out
}

var (
	statesSorted = Of(StateSorted, StateSortedAscending, StateSortedDescending)
)

// Reason is why output is being produced (controlTypes.OutputReason).
type Reason int

const (
	ReasonNone Reason = iota
	ReasonFocus
	ReasonFocusEntered
	ReasonMouse
	ReasonQuery
	ReasonChange
	ReasonMessage
	ReasonSayAll
	ReasonCaret
	ReasonOnlyCache
	ReasonQuickNav
)

// IsCurrent is the normalised aria-current value.
type IsCurrent string

var currentLabels = map[IsCurrent]string{
	"true": "current", "page": "current page", "step": "current step",
	"location": "current location", "date": "current date", "time": "current time",
}

// ParseCurrent normalises an IA2 "current" attribute; unknown values mean not current.
func ParseCurrent(v string) IsCurrent {
	if _, ok := currentLabels[IsCurrent(v)]; ok {
		return IsCurrent(v)
	}
	return ""
}

func (c IsCurrent) Label() string { return currentLabels[c] }

// TransformRoleStates ports roleAndStateSpecialCases.transformRoleStates.
func TransformRoleStates(role Role, states States) (Role, States) {
	if (role == RoleProgressbar || role == RoleBusyIndicator) &&
		(states.Has(StateIndeterminate) || states.Has(StateHalfchecked)) {
		return RoleBusyIndicator, states.Without(StateHalfchecked).With(StateIndeterminate)
	}
	return role, states
}

func in(r Role, roles ...Role) bool {
	for _, x := range roles {
		if r == x {
			return true
		}
	}
	return false
}

func positive(cfg *config.Config, role Role, states States, reason Reason, pos States) States {
	if role == RoleEditabletext {
		pos = pos.Without(StateEditable)
	}
	if role != RoleLink {
		pos = pos.Without(StateVisited, StateInternalLink)
	}
	pos = pos.Without(StateSelectable)
	if !cfg.ReportMultiSelect || in(role, RoleListitem, RoleTreeviewitem, RoleMenuitem, RoleTablerow, RoleTablecell, RoleCheckbox) {
		pos = pos.Without(StateMultiselectable)
	}
	pos = pos.Without(StateFocusable, StateCheckable)
	if pos.Has(StateDragging) {
		pos = pos.Without(StateDraggable)
	}
	if role == RoleCombobox {
		pos = pos.Without(StateHaspopup)
	}
	if !cfg.Format.ReportClickable || role.Clickable() {
		pos = pos.Without(StateClickable)
	}
	if !cfg.Format.ReportLinkType {
		pos = pos.Without(StateInternalLink)
	}
	if reason == ReasonQuery {
		return pos
	}
	pos = pos.Without(StateDefunct, StateModal, StateFocused, StateOffscreen, StateInvisible, StateIndeterminate)
	if reason != ReasonChange {
		pos = pos.Without(StateLinked)
		if in(role, RoleListitem, RoleTreeviewitem, RoleMenuitem, RoleTablerow, RoleCheckbox) && states.Has(StateSelectable) {
			pos = pos.Without(StateSelected)
		}
	}
	if !in(role, RoleEditabletext, RoleCheckbox) {
		pos = pos.Without(StateReadonly)
	}
	if role == RoleCheckbox {
		pos = pos.Without(StatePressed)
	}
	if role == RoleMenuitem && pos.Has(StateHaspopup) {
		pos = pos.Without(StateCollapsed, StateExpanded)
	}
	if !states.Has(StateFocusable) {
		pos = pos.Without(StateEditable)
	}
	return pos
}

func negative(role Role, states States, reason Reason, neg States) States {
	var speak States
	if states.Has(StateSelectable) && states.Has(StateFocusable) &&
		(reason == ReasonFocus || (reason == ReasonChange && states.Has(StateFocused))) &&
		in(role, RoleListitem, RoleTreeviewitem, RoleTablerow, RoleTablecell, RoleTablecolumnheader, RoleTablerowheader, RoleCheckbox) {
		speak = speak.With(StateSelected)
	}
	if (in(role, RoleCheckbox, RoleRadiobutton, RoleCheckmenuitem) || states.Has(StateCheckable)) &&
		!states.Has(StateHalfchecked) && (reason != ReasonChange || states.Has(StateFocused)) {
		speak = speak.With(StateChecked)
	}
	if role == RoleTogglebutton && !states.Has(StateHalfPressed) {
		speak = speak.With(StatePressed)
	}
	if role == RoleSwitch && !states.Has(StateOn) {
		speak = speak.With(StateOn)
	}
	if reason != ReasonChange {
		return speak &^ states
	}
	speak = speak.With(StateDroptarget) & neg
	if neg.Has(StateHalfchecked) && !states.Has(StateChecked) {
		speak = speak.With(StateChecked)
	}
	if neg.Has(StateHalfPressed) && !states.Has(StatePressed) {
		speak = speak.With(StatePressed)
	}
	if neg&statesSorted != 0 && states&statesSorted == 0 {
		speak = speak.With(StateSorted)
	}
	return speak
}

// ProcessAndLabelStates ports processAndLabelStates: the state words to speak, in order.
//
// states are the object's real states. pos and neg are the states to consider;
// for ReasonChange they are those that turned on and off.
func ProcessAndLabelStates(cfg *config.Config, role Role, states States, reason Reason, pos, neg States) []string {
	pos = positive(cfg, role, states, reason, pos)
	neg = negative(role, states, reason, neg)
	var out []string
	for _, s := range (pos | neg).List() {
		if pos.Has(s) {
			out = append(out, s.Label())
		} else {
			out = append(out, s.NegativeLabel())
		}
	}
	return out
}
