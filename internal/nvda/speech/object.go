package speech

import (
	"strconv"
	"strings"

	"nvda-web/internal/ia2"
	"nvda-web/internal/nvda/config"
	ct "nvda-web/internal/nvda/controltypes"
	"nvda-web/internal/nvda/textinfo"
)

// Object is the NVDAObject view of a control, used when speaking focus.
type Object struct {
	*textinfo.ControlField
	Value string
}

// NewObject builds an object's properties. Ported from NVDAObjects/IAccessible/ia2Web.py.
func NewObject(a *ia2.Accessible, docURL string) Object {
	f := textinfo.Normalize(a, docURL)
	f.Name = a.Name
	f.States = f.States.Without(ct.StateClickable) // only buffer fields have it
	if strings.Contains(a.Attrs["xml-roles"], "gridcell") {
		f.States = f.States.With(ct.StateFocusable)
	}
	if f.Role == ct.RoleDocument {
		// Document.value is None
		return Object{ControlField: f}
	}
	if a.Role == ia2.RoleSystemAlert {
		// Alerts describe themselves with their text content (behaviors.Dialog).
		if f.Description == "" {
			f.Description = strings.Join(strings.Fields(textinfo.TextFrom(a)), " ")
		}
	}
	return Object{ControlField: f, Value: a.Value}
}

// HasNavigableText ports _hasNavigableText: the caret can move inside these objects.
func (o Object) HasNavigableText() bool {
	return o.Role == ct.RoleEditabletext || o.Role == ct.RoleDocument || o.States.Has(ct.StateEditable)
}

// Presentable ports isPresentableFocusAncestor.
func (o Object) Presentable(cfg *config.Config) bool {
	switch o.Role {
	case ct.RoleTreeviewitem, ct.RoleListitem, ct.RoleProgressbar, ct.RoleEditabletext, ct.RoleTablerow:
		return false
	}
	return o.content(cfg)
}

// content ports presentationType == presType_content.
func (o Object) content(cfg *config.Config) bool {
	if o.States.Has(ct.StateInvisible) {
		return false
	}
	if (o.Role == ct.RoleLandmark || o.Role == ct.RoleRegion || o.Landmark != "") && !cfg.Format.ReportLandmarks {
		return false
	}
	if o.RoleText != "" {
		return true
	}
	switch o.Role {
	case ct.RoleStatictext, ct.RoleUnknown, ct.RolePane, ct.RoleTextframe, ct.RoleRootpane, ct.RoleLayeredpane,
		ct.RoleScrollpane, ct.RoleSplitpane, ct.RoleSection, ct.RoleParagraph, ct.RoleTitlebar, ct.RoleLabel,
		ct.RoleWhitespace, ct.RoleBorder:
		return false
	}
	if strings.TrimSpace(o.Name) == "" && strings.TrimSpace(o.Description) == "" {
		switch o.Role {
		case ct.RoleWindow, ct.RolePanel, ct.RolePropertypage, ct.RoleGrouping, ct.RoleOptionpane,
			ct.RoleInternalframe, ct.RoleForm, ct.RoleTablebody, ct.RoleRegion:
			return false
		}
	}
	return o.Table == nil || !o.Table.Layout
}

// Spoken is what was last said about an object, to detect changes.
type Spoken struct {
	States                          ct.States
	Name, Value, Description, Error string
	Current                         ct.IsCurrent
}

// Cache records the object's properties without speaking.
func (o Object) Cache() Spoken {
	s := Spoken{States: o.States, Name: o.Name, Value: o.Value, Description: o.Description, Current: o.Current}
	if o.HasNavigableText() {
		s.Value = "" // text changes are reported by caret and typing events
	}
	if o.States.Has(ct.StateInvalidEntry) {
		s.Error = o.ErrorMessage
	}
	return s
}

// Object ports getObjectSpeech. The text content of editable objects is spoken by the caller.
func (s *Speaker) Object(o Object, reason ct.Reason) []string {
	entered := reason == ct.ReasonFocusEntered
	if entered {
		reason = ct.ReasonFocus
	}
	a := o.Acc
	p := Props{
		Name: o.Name, Role: o.Role, HasRole: true, RoleText: o.RoleText, Value: o.Value,
		States: o.States, RealStates: o.States, HasStates: true,
		Description: o.Description, KeyboardShortcut: o.KeyboardShortcut, Current: o.Current,
		HasDetails: o.HasDetails && s.Config.ReportDetails, DetailsRoles: o.DetailsRoles,
		Index: a.PosInSet, Similar: a.SetSize, Level: o.Level,
	}
	if o.Role == ct.RoleLandmark && o.Landmark != "" && p.RoleText == "" {
		p.RoleText = landmarkText(o.Landmark)
	}
	if o.HasNavigableText() && !entered {
		p.Value = ""
	}
	if o.States.Has(ct.StateInvalidEntry) {
		p.ErrorMessage = o.ErrorMessage
	}
	if !s.Config.ReportObjectDescriptions && o.DescriptionFrom != "aria-description" {
		p.Description = ""
	}
	if p.Description == p.Name {
		p.Description = ""
	}
	if !s.Config.ReportKeyboardShortcuts {
		p.KeyboardShortcut = ""
	}
	if !s.Config.ReportObjectPositionInformation {
		p.Index, p.Level = 0, ""
	}
	if entered {
		p.Value, p.Level = "", ""
		if o.Role != ct.RoleList {
			p.KeyboardShortcut = ""
		}
	}
	if c := a.Cell; c != nil {
		p.Index = 0
		p.Table, p.Row, p.Col, p.RowSpan, p.ColSpan = c.Table.ID, c.Row+1, c.Col+1, c.RowSpan, c.ColSpan
		if v, err := strconv.Atoi(a.Attrs["rowindex"]); err == nil {
			p.Row = v
		}
		if v, err := strconv.Atoi(a.Attrs["colindex"]); err == nil {
			p.Col = v
		}
		p.CellCoords = s.Config.Format.ReportTableCellCoords
		p.RowHeader, p.ColHeader = headerNames(a, c.RowHeaders), headerNames(a, c.ColHeaders)
	}
	if reason == ct.ReasonFocus && p.States.Has(ct.StateSelectable) && p.States.Has(ct.StateFocusable) &&
		p.States.Has(ct.StateSelected) && selectedSiblings(a) == 1 {
		p.States = p.States.Without(ct.StateSelected, ct.StateSelectable)
	}
	return s.Properties(reason, p)
}

func landmarkText(l string) string {
	if l == "contentinfo" {
		l = "content info"
	}
	return l + " landmark"
}

func headerNames(self *ia2.Accessible, cells []*ia2.Accessible) string {
	var out []string
	for _, c := range cells {
		if c != self && c.Name != "" {
			out = append(out, c.Name)
		}
	}
	return strings.Join(out, " ")
}

func selectedSiblings(a *ia2.Accessible) int {
	n := 0
	if a.Parent != nil {
		for _, c := range a.Parent.Children {
			if c.Is(ia2.StateSelected) {
				n++
			}
		}
	}
	return n
}

// Changes speaks what is different about an object since it was last cached.
func (s *Speaker) Changes(o Object, old Spoken) []string {
	now := o.Cache()
	p := Props{Role: o.Role, RealStates: o.States}
	if now.States != old.States {
		p.HasStates = true
		p.States, p.Negative = now.States&^old.States, old.States&^now.States
	}
	if now.Name != old.Name {
		p.Name = now.Name
	}
	if now.Value != old.Value {
		p.Value = now.Value
	}
	if now.Description != old.Description && s.Config.ReportObjectDescriptions {
		p.Description = now.Description
	}
	if now.Error != old.Error {
		p.ErrorMessage = now.Error
	}
	if now.Current != old.Current {
		p.Current = now.Current
	}
	return s.Properties(ct.ReasonChange, p)
}
