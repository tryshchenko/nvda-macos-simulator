// Package textinfo ports NVDA's text fields: text annotated with the controls and
// formatting that surround it.
//
// Ported from NVDA source/textInfos/__init__.py.
package textinfo

import (
	"nvda-web/internal/ax"
	"nvda-web/internal/ia2"
	"nvda-web/internal/nvda/config"
	ct "nvda-web/internal/nvda/controltypes"
)

// ControlField describes a control that encloses text.
type ControlField struct {
	ID  ax.ID
	Acc *ia2.Accessible

	Role     ct.Role
	States   ct.States
	RoleText string
	Landmark string
	Level    string

	Name                 string
	ExplicitName         bool
	AlwaysReportName     bool
	LabelledByContent    bool
	Description          string
	DescriptionFrom      string
	DescriptionIsContent bool
	Placeholder          string
	ErrorMessage         string
	KeyboardShortcut     string
	Current              ct.IsCurrent
	HasDetails           bool
	DetailsRoles         []ct.Role // RoleUnknown means unspecified details

	IsBlock, IsHidden bool
	// ChildControls counts non-empty child controls, used for list sizes.
	ChildControls int

	Table *TableField
}

// TableField holds table and cell attributes.
type TableField struct {
	ID                      ax.ID
	IsCell                  bool
	Layout                  bool
	Rows, Cols              int
	PresRows, PresCols      int
	Row, Col                int
	PresRow, PresCol        int
	RowSpan, ColSpan        int
	RowHeader, ColumnHeader string
}

// FormatField describes text formatting.
type FormatField struct {
	InvalidSpelling, InvalidGrammar bool
	Bold, Italic                    bool
	Language                        string
}

// Kind is the kind of a Command.
type Kind int

const (
	Text Kind = iota
	ControlStart
	ControlEnd
	FormatChange
)

// Command is text, or the start or end of a field.
type Command struct {
	Kind    Kind
	Text    string
	Control *ControlField
	Format  FormatField
}

// Category says how a control field is presented.
type Category int

const (
	Layout Category = iota
	SingleLine
	Marker
	Container
	Cell
)

func in(r ct.Role, roles ...ct.Role) bool {
	for _, x := range roles {
		if r == x {
			return true
		}
	}
	return false
}

// PresentationCategory ports ControlField.getPresentationCategory.
func (f *ControlField) PresentationCategory(ancestors []*ControlField, cfg *config.Format, reason ct.Reason, extraDetail bool) Category {
	role, states := f.Role, f.States
	if in(role, ct.RoleTable, ct.RoleTablecell, ct.RoleTablerowheader, ct.RoleTablecolumnheader) {
		table := f
		if role != ct.RoleTable {
			table = nil
			for i := len(ancestors) - 1; i >= 0; i-- {
				if ancestors[i].Role == ct.RoleTable {
					table = ancestors[i]
					break
				}
			}
		}
		if table == nil || (!cfg.IncludeLayoutTables && table.Table != nil && table.Table.Layout) || table.IsHidden {
			return Layout
		}
	}
	switch reason {
	case ct.ReasonCaret, ct.ReasonSayAll, ct.ReasonFocus, ct.ReasonQuickNav:
		if role == ct.RoleLink && !cfg.ReportLinks ||
			role == ct.RoleGraphic && !cfg.ReportGraphics ||
			role == ct.RoleHeading && !cfg.ReportHeadings ||
			role == ct.RoleBlockquote && !cfg.ReportBlockQuotes ||
			role == ct.RoleGrouping && (f.Name == "" || !cfg.ReportGroupings) ||
			in(role, ct.RoleTable, ct.RoleTablecell, ct.RoleTablerowheader, ct.RoleTablecolumnheader) && !cfg.ReportTables ||
			in(role, ct.RoleList, ct.RoleListitem) && states.Has(ct.StateReadonly) && !cfg.ReportLists ||
			role == ct.RoleArticle && !cfg.ReportArticles ||
			role == ct.RoleMarkedContent && !cfg.ReportHighlight ||
			in(role, ct.RoleFrame, ct.RoleInternalframe) && !cfg.ReportFrames ||
			in(role, ct.RoleDeletedContent, ct.RoleInsertedContent) && !cfg.ReportRevisions ||
			(role == ct.RoleLandmark || f.Landmark != "") && !cfg.ReportLandmarks ||
			role == ct.RoleRegion && (f.Name == "" || !cfg.ReportLandmarks) ||
			in(role, ct.RoleFigure, ct.RoleCaption) && !cfg.ReportFigures {
			return Layout
		}
	}
	switch {
	case in(role, ct.RoleDeletedContent, ct.RoleInsertedContent, ct.RoleLink, ct.RoleHeading, ct.RoleButton,
		ct.RoleRadiobutton, ct.RoleCheckbox, ct.RoleSwitch, ct.RoleGraphic, ct.RoleChart, ct.RoleMenuitem, ct.RoleTab,
		ct.RoleCombobox, ct.RoleSlider, ct.RoleSpinbutton, ct.RoleProgressbar, ct.RoleBusyIndicator, ct.RoleTogglebutton,
		ct.RoleMenubutton, ct.RoleTreeview, ct.RoleCheckmenuitem, ct.RoleRadiomenuitem),
		role == ct.RoleEditabletext && !states.Has(ct.StateMultiline) && (!states.Has(ct.StateReadonly) || states.Has(ct.StateFocusable)),
		role == ct.RoleList && !states.Has(ct.StateReadonly):
		return SingleLine
	case in(role, ct.RoleSeparator, ct.RoleFootnote, ct.RoleEndnote, ct.RoleEmbeddedobject, ct.RoleMath),
		extraDetail && role == ct.RoleListitem:
		return Marker
	case in(role, ct.RoleApplication, ct.RoleDialog):
		if len(ancestors) > 0 {
			return Marker
		}
		return Layout
	case in(role, ct.RoleTablecell, ct.RoleTablecolumnheader, ct.RoleTablerowheader):
		return Cell
	case in(role, ct.RoleBlockquote, ct.RoleGrouping, ct.RoleFigure, ct.RoleCaption, ct.RoleRegion, ct.RoleFrame,
		ct.RoleInternalframe, ct.RoleToolbar, ct.RoleMenubar, ct.RolePopupmenu, ct.RoleTable, ct.RoleArticle, ct.RoleMarkedContent),
		role == ct.RoleEditabletext && states.Has(ct.StateMultiline) && (!states.Has(ct.StateReadonly) || states.Has(ct.StateFocusable)),
		role == ct.RoleList && states.Has(ct.StateReadonly),
		role == ct.RoleLandmark || f.Landmark != "",
		states.Has(ct.StateFocusable) && states.Has(ct.StateEditable):
		return Container
	}
	if f.RoleText != "" {
		if f.IsBlock {
			return Container
		}
		return SingleLine
	}
	return Layout
}
