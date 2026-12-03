// Package speech ports NVDA's announcement composition: which properties of a
// control are spoken, in which order, and when.
//
// Ported from NVDA source/speech/speech.py. It produces text, not audio.
package speech

import (
	"fmt"
	"strings"
	"unicode"

	"nvda-web/internal/ax"
	"nvda-web/internal/nvda/aria"
	"nvda-web/internal/nvda/config"
	ct "nvda-web/internal/nvda/controltypes"
	"nvda-web/internal/nvda/textinfo"
)

// Unit is the amount of text being read.
type Unit int

const (
	UnitNone Unit = iota
	UnitCharacter
	UnitWord
	UnitLine
	UnitParagraph
)

// Speaker holds the state NVDA keeps between announcements, so that only what
// changed is spoken.
type Speaker struct {
	Config *config.Config

	oldTreeLevel           string
	oldTable               ax.ID
	oldRow, oldCol         int
	oldRowSpan, oldColSpan int
	controlStack           []*textinfo.ControlField
	format                 textinfo.FormatField
}

// Join renders a speech sequence the way NVDA's system tests record it: chunks are
// trimmed and separated by two spaces.
func Join(seq []string) string {
	var b strings.Builder
	for _, s := range seq {
		if s == "" {
			continue
		}
		s = strings.Map(func(r rune) rune {
			if r == 0 || r == '\r' || r == '\n' {
				return ' '
			}
			return r
		}, s)
		b.WriteString(strings.TrimSpace(s))
		b.WriteString("  ")
	}
	return strings.TrimSpace(b.String())
}

// IsBlank ports isBlank.
func IsBlank(s string) bool {
	for _, r := range s {
		if !unicode.IsSpace(r) && r != 0 {
			return false
		}
	}
	return true
}

// Reset forgets what was spoken, as happens when a new document loads.
func (s *Speaker) Reset() { *s = Speaker{Config: s.Config} }

// Props are the property values getPropertiesSpeech can speak. Zero values are not spoken.
type Props struct {
	Name     string
	Role     ct.Role
	HasRole  bool // speak the role
	RoleText string
	Value    string
	// States to speak, with the object's real states for context.
	States, RealStates, Negative ct.States
	HasStates                    bool
	Description                  string
	KeyboardShortcut             string
	Table                        ax.ID
	Row, Col, RowSpan, ColSpan   int
	RowHeader, ColHeader         string
	CellCoords                   bool
	RowCount, ColCount           int
	Current                      ct.IsCurrent
	HasDetails                   bool
	DetailsRoles                 []ct.Role
	Placeholder                  string
	Index, Similar               int
	Level                        string
	ErrorMessage                 string
}

// Properties ports getPropertiesSpeech.
func (s *Speaker) Properties(reason ct.Reason, p Props) []string {
	var out []string
	add := func(t string) {
		if t != "" {
			out = append(out, t)
		}
	}
	add(p.Name)
	value := p.Value
	if p.Role.SilentValue() {
		value = ""
	}
	if p.HasRole && p.Role != ct.RoleChartelement {
		quiet := reason == ct.ReasonSayAll || reason == ct.ReasonCaret || reason == ct.ReasonFocus || reason == ct.ReasonQuickNav
		identified := p.Name != "" || value != "" || p.Row > 0 || p.Col > 0
		if (p.RoleText != "" || !quiet || !identified || !p.Role.SilentOnFocus()) &&
			(p.Role != ct.RoleMath || (reason != ct.ReasonCaret && reason != ct.ReasonSayAll)) {
			if p.RoleText != "" {
				add(p.RoleText)
			} else {
				add(p.Role.Label())
			}
		}
	}
	add(value)
	if p.HasStates || p.Negative != 0 {
		out = append(out, ct.ProcessAndLabelStates(s.Config, p.Role, p.RealStates, reason, p.States, p.Negative)...)
	}
	add(p.Description)
	add(p.KeyboardShortcut)
	if p.Row > 0 || p.Col > 0 {
		out = append(out, s.cell(p)...)
	}
	add(countText(p.RowCount, p.ColCount))
	if p.RowCount > 0 || p.ColCount > 0 {
		s.oldTable = 0
	}
	add(p.Current.Label())
	if p.HasDetails {
		if len(p.DetailsRoles) == 0 {
			add("has details")
		}
		for _, r := range p.DetailsRoles {
			if r == ct.RoleUnknown {
				add("has details")
			} else {
				add("has " + r.Label())
			}
		}
	}
	add(p.Placeholder)
	if p.Index > 0 && p.Index <= p.Similar {
		add(fmt.Sprintf("%d of %d", p.Index, p.Similar))
	}
	if p.Level != "" {
		l := "level " + p.Level
		if p.HasRole && (p.Role == ct.RoleTreeviewitem || p.Role == ct.RoleListitem) && p.Level != s.oldTreeLevel {
			out = append([]string{l}, out...)
			s.oldTreeLevel = p.Level
		} else {
			add(l)
		}
	}
	add(p.ErrorMessage)
	return out
}

func (s *Speaker) cell(p Props) []string {
	var out []string
	same := p.Table != 0 && p.Table == s.oldTable
	if p.Table != 0 {
		s.oldTable = p.Table
	}
	rs, cs := max(p.RowSpan, 1), max(p.ColSpan, 1)
	if p.Row > 0 && (!same || p.Row != s.oldRow || rs != s.oldRowSpan) {
		if p.RowHeader != "" {
			out = append(out, p.RowHeader)
		}
		if p.CellCoords {
			out = append(out, fmt.Sprintf("row %d", p.Row))
			if rs > 1 && cs <= 1 {
				out = append(out, fmt.Sprintf("through %d", p.Row+rs-1))
			}
		}
		s.oldRow, s.oldRowSpan = p.Row, rs
	}
	if p.Col > 0 && (!same || p.Col != s.oldCol || cs != s.oldColSpan) {
		if p.ColHeader != "" {
			out = append(out, p.ColHeader)
		}
		if p.CellCoords {
			out = append(out, fmt.Sprintf("column %d", p.Col))
			if cs > 1 && rs <= 1 {
				out = append(out, fmt.Sprintf("through %d", p.Col+cs-1))
			}
		}
		s.oldCol, s.oldColSpan = p.Col, cs
	}
	if p.CellCoords && rs > 1 && cs > 1 {
		out = append(out, fmt.Sprintf("through row %d column %d", p.Row+rs-1, p.Col+cs-1))
	}
	return out
}

func plural(n int, unit string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, unit)
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

func countText(rows, cols int) string {
	switch {
	case rows > 0 && cols > 0:
		return "with " + plural(rows, "row") + " and " + plural(cols, "column")
	case cols > 0:
		return "with " + plural(cols, "column")
	case rows > 0:
		return "with " + plural(rows, "row")
	}
	return ""
}

// fieldType says how a control field relates to the text being read.
type fieldType int

const (
	addedToStack fieldType = iota // start_addedToControlFieldStack
	inStack                       // start_inControlFieldStack
	startRelative
	removedFromStack // end_removedFromControlFieldStack
	endInStack       // end_inControlFieldStack
	endRelative
)

// controlField ports getControlFieldSpeech.
func (s *Speaker) controlField(f *textinfo.ControlField, ancestors []*textinfo.ControlField, ft fieldType, cfg *config.Format, extra bool, reason ct.Reason) []string {
	if f.IsHidden {
		return nil
	}
	cat := f.PresentationCategory(ancestors, cfg, reason, extra)
	role := f.Role
	jump := reason == ct.ReasonFocus || reason == ct.ReasonQuickNav
	name := ""
	if jump || f.AlwaysReportName {
		name = f.Name
	}
	errorMessage := ""
	if f.States.Has(ct.StateInvalidEntry) {
		errorMessage = f.ErrorMessage
	}
	annotation := s.Config.ReportAriaDescription && !f.DescriptionIsContent && f.DescriptionFrom == "aria-description" &&
		(jump || reason == ct.ReasonCaret || reason == ct.ReasonSayAll)
	description := ""
	if s.Config.ReportObjectDescriptions && !f.DescriptionIsContent && jump || annotation {
		description = f.Description
	}
	var table *textinfo.TableField
	if cat != textinfo.Layout {
		table = f.Table
	}

	var roleSeq []string
	switch {
	case f.RoleText != "":
		roleSeq = []string{f.RoleText}
	case role == ct.RoleLandmark && f.Landmark != "":
		roleSeq = []string{aria.LandmarkRoles[f.Landmark] + " " + ct.RoleLandmark.Label()}
	default:
		roleSeq = s.Properties(reason, Props{Role: role, HasRole: true})
	}
	stateSeq := s.Properties(reason, Props{Role: role, States: f.States, RealStates: f.States, HasStates: true})
	var shortcut []string
	if s.Config.ReportKeyboardShortcuts {
		shortcut = s.Properties(reason, Props{KeyboardShortcut: f.KeyboardShortcut})
	}
	currentSeq := s.Properties(reason, Props{Current: f.Current})
	var detailsSeq []string
	if s.Config.ReportDetails {
		detailsSeq = s.Properties(reason, Props{HasDetails: f.HasDetails, DetailsRoles: f.DetailsRoles})
	}
	nameSeq := s.Properties(reason, Props{Name: name})
	descSeq := s.Properties(reason, Props{Description: description})
	levelSeq := s.Properties(reason, Props{Level: f.Level})

	var entry, withinLine, exitLine, exitOther bool
	switch cat {
	case textinfo.SingleLine:
		entry, withinLine, exitOther = true, true, true
	case textinfo.Marker, textinfo.Cell:
		entry = true
	case textinfo.Container:
		entry, exitOther = true, true
		exitLine = f.RoleText != "" || role != ct.RoleLandmark
	}
	contentFirst := jump && (cat != textinfo.Container || role == ct.RoleArticle) && table == nil &&
		!f.States.Has(ct.StateEditable)
	switch role {
	case ct.RoleEditabletext, ct.RoleCombobox, ct.RoleTreeview, ct.RoleList, ct.RoleLandmark, ct.RoleRegion:
		contentFirst = false
	}

	listSize := ""
	switch {
	case f.ChildControls > 0 && ft == addedToStack && role == ct.RoleList && f.States.Has(ct.StateReadonly):
		listSize = "with " + plural(f.ChildControls, "item")
	case ft == addedToStack && role == ct.RoleTable && table != nil:
		rows, cols := table.Rows, table.Cols
		if table.PresRows > 0 {
			rows = table.PresRows
		}
		if table.PresCols > 0 {
			cols = table.PresCols
		}
		return concat(nameSeq, roleSeq, stateSeq, s.Properties(ct.ReasonQuery, Props{RowCount: rows, ColCount: cols}), levelSeq)
	case len(nameSeq) > 0 && jump && ft == addedToStack &&
		(role == ct.RoleGrouping || role == ct.RolePropertypage || role == ct.RoleLandmark || role == ct.RoleRegion):
		if role != ct.RoleLandmark && role != ct.RoleRegion || s.Config.Format.ReportLandmarks {
			return concat(nameSeq, roleSeq)
		}
		return nameSeq
	case (ft == addedToStack || ft == startRelative) && table != nil &&
		(role == ct.RoleTablecell || role == ct.RoleTablecolumnheader || role == ct.RoleTablerowheader):
		p := Props{Table: table.ID, Row: table.Row, Col: table.Col, RowSpan: table.RowSpan, ColSpan: table.ColSpan, CellCoords: cfg.ReportTableCellCoords}
		if table.PresRow > 0 {
			p.Row = table.PresRow
		}
		if table.PresCol > 0 {
			p.Col = table.PresCol
		}
		if h := cfg.ReportTableHeaders; h == config.TableHeadersRowsAndColumns || h == config.TableHeadersRows {
			p.RowHeader = table.RowHeader
		}
		if h := cfg.ReportTableHeaders; h == config.TableHeadersRowsAndColumns || h == config.TableHeadersColumns {
			p.ColHeader = table.ColumnHeader
		}
		return concat(s.Properties(ct.ReasonQuery, p), stateSeq, currentSeq, detailsSeq)
	}

	starting := ft == addedToStack || ft == startRelative
	switch {
	case entry && (contentFirst && (ft == endRelative || ft == endInStack) || !contentFirst && starting),
		withinLine && !contentFirst && !extra && ft == inStack:
		if f.ExplicitName && f.LabelledByContent {
			nameSeq = nil // the content will speak it
		}
		a, b := roleSeq, stateSeq
		if role == ct.RoleLink {
			a, b = stateSeq, roleSeq
		}
		return concat(nameSeq, a, b, []string{listSize}, currentSeq, detailsSeq,
			s.Properties(reason, Props{Placeholder: f.Placeholder}), descSeq, levelSeq, shortcut,
			s.Properties(reason, Props{ErrorMessage: errorMessage}))
	case (ft == removedFromStack || ft == endRelative) && len(roleSeq) > 0 && (!extra && exitLine || extra && exitOther):
		return []string{"out of " + strings.Join(roleSeq, " ")}
	case !entry && starting:
		var out []string
		out = append(out, currentSeq...)
		out = append(out, detailsSeq...)
		if annotation {
			out = append(out, descSeq...)
		}
		if role == ct.RoleTreeviewitem {
			for _, st := range []ct.State{ct.StateExpanded, ct.StateCollapsed} {
				if f.States.Has(st) {
					out = append(out, s.Properties(reason, Props{Role: role, States: ct.Of(st), RealStates: ct.Of(st), HasStates: true})...)
					break
				}
			}
			out = append(out, levelSeq...)
		}
		return out
	}
	return nil
}

func concat(parts ...[]string) []string {
	var out []string
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// formatField ports the part of getFormatFieldSpeech that is on by default in browsers.
func (s *Speaker) formatField(f textinfo.FormatField, cfg *config.Format, extra bool) []string {
	var out []string
	old := s.format
	if cfg.ReportSpellingErrors {
		for _, e := range []struct {
			now, was bool
			what     string
		}{{f.InvalidSpelling, old.InvalidSpelling, "spelling error"}, {f.InvalidGrammar, old.InvalidGrammar, "grammar error"}} {
			switch {
			case e.now && !e.was:
				out = append(out, e.what)
			case !e.now && e.was && extra:
				out = append(out, "out of "+e.what)
			}
		}
	}
	s.format = f
	return out
}

// TextOptions controls SpeakText.
type TextOptions struct {
	Unit   Unit
	Reason ct.Reason
	// Format overrides the documentFormatting settings.
	Format *config.Format
	// NoCache speaks without looking at, or changing, what was spoken before.
	NoCache        bool
	SuppressBlanks bool
}

// Text ports getTextInfoSpeech. It returns zero or more utterances.
func (s *Speaker) Text(cmds []textinfo.Command, o TextOptions) [][]string {
	cfg := s.Config.Format
	if o.Format != nil {
		cfg = *o.Format
	}
	extra := o.Unit == UnitCharacter || o.Unit == UnitWord
	reason := o.Reason
	if o.NoCache {
		saved := *s
		defer func() { *s = saved }()
		s.controlStack, s.format = nil, textinfo.FormatField{}
	}
	if o.Unit == UnitParagraph && reason == ct.ReasonCaret {
		cfg.ReportSpellingErrors = false
	}

	// Split off the fields that enclose the whole range.
	var stack []*textinfo.ControlField
	var initial textinfo.FormatField
	i := 0
	for ; i < len(cmds) && (cmds[i].Kind == textinfo.ControlStart || cmds[i].Kind == textinfo.FormatChange); i++ {
		if cmds[i].Kind == textinfo.ControlStart {
			stack = append(stack, cmds[i].Control)
		} else {
			initial = cmds[i].Format
		}
	}
	end := len(cmds)
	for end > i && cmds[end-1].Kind == textinfo.ControlEnd {
		end--
	}
	body := cmds[i:end]
	old := s.controlStack
	common := 0
	for common < len(stack) && common < len(old) && stack[common].ID == old[common].ID {
		common++
	}

	var seq []string
	if reason != ct.ReasonFocus && reason != ct.ReasonQuickNav {
		for k := len(old) - 1; k >= common; k-- {
			seq = append(seq, s.controlField(old[k], old[:k], removedFromStack, &cfg, extra, reason)...)
		}
	}
	blank := true
	if !extra {
		for k := 0; k < common; k++ {
			if t := s.controlField(stack[k], stack[:k], inStack, &cfg, extra, reason); len(t) > 0 {
				seq = append(seq, t...)
				blank = false
			}
			blank = blank && stack[k].Role != ct.RoleMath
		}
	}
	inClickable := false
	clickable := func(f *textinfo.ControlField, anc []*textinfo.ControlField) []string {
		if inClickable || !cfg.ReportClickable || !f.States.Has(ct.StateClickable) {
			return nil
		}
		inClickable = true
		if f.PresentationCategory(anc, &cfg, reason, false) == textinfo.Layout {
			return []string{ct.StateClickable.Label()}
		}
		return nil
	}
	for k := common; k < len(stack); k++ {
		t := clickable(stack[k], stack[:k])
		t = append(t, s.controlField(stack[k], stack[:k], addedToStack, &cfg, extra, reason)...)
		if len(t) > 0 {
			seq = append(seq, t...)
			blank = false
		}
		blank = blank && stack[k].Role != ct.RoleMath
	}
	common = len(stack)
	seq = append(seq, s.formatField(initial, &cfg, extra)...)

	cache := func(st []*textinfo.ControlField) {
		s.controlStack = append([]*textinfo.ControlField(nil), st...)
	}
	// A single character is spelled, separately from the fields around it.
	if extra && len(body) > 0 && body[0].Kind == textinfo.Text {
		first := strings.TrimSpace(body[0].Text)
		if IsBlank(body[0].Text) {
			first = body[0].Text
		}
		onlyEnds := true
		for _, c := range body[1:] {
			onlyEnds = onlyEnds && c.Kind == textinfo.ControlEnd
		}
		if len([]rune(first)) == 1 && onlyEnds {
			cache(stack)
			if reason == ct.ReasonOnlyCache {
				return nil
			}
			var out [][]string
			if len(seq) > 0 {
				out = append(out, seq)
			}
			return append(out, []string{CharacterName(first)})
		}
	}

	var rel []string
	inChunk := false
	inClickable = false
	for _, c := range body {
		switch c.Kind {
		case textinfo.Text:
			inClickable = false
			if c.Text == "" {
				continue
			}
			if inChunk {
				rel[len(rel)-1] += c.Text
			} else {
				rel = append(rel, c.Text)
				inChunk = true
			}
		case textinfo.ControlStart:
			inChunk = false
			rel = append(rel, clickable(c.Control, stack)...)
			rel = append(rel, s.controlField(c.Control, stack, startRelative, &cfg, extra, reason)...)
			stack = append(stack[:len(stack):len(stack)], c.Control)
		case textinfo.ControlEnd:
			inClickable, inChunk = false, false
			if len(stack) == 0 {
				continue
			}
			last := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			rel = append(rel, s.controlField(last, stack, endRelative, &cfg, extra, reason)...)
			common = min(common, len(stack))
		case textinfo.FormatChange:
			if t := s.formatField(c.Format, &cfg, extra); len(t) > 0 {
				inChunk = false
				rel = append(rel, t...)
			}
		}
	}
	for _, t := range rel {
		if !IsBlank(t) {
			seq = append(seq, rel...)
			blank = false
			break
		}
	}
	if !extra {
		for k := min(len(stack), common) - 1; k >= 0; k-- {
			if t := s.controlField(stack[k], stack[:k], endInStack, &cfg, extra, reason); len(t) > 0 {
				seq = append(seq, t...)
				blank = false
			}
		}
	}
	if !o.SuppressBlanks && reason != ct.ReasonSayAll && blank {
		seq = append(seq, "blank")
	}
	cache(stack)
	if reason == ct.ReasonOnlyCache || len(seq) == 0 {
		return nil
	}
	return [][]string{seq}
}

// CharacterName is how a lone character is spoken. Letters and digits speak for
// themselves; NVDA's full symbol dictionary belongs to audio output.
func CharacterName(c string) string {
	switch c {
	case " ", " ":
		return "space"
	case "\n", "\r", "\r\n":
		return "line feed"
	case "\t":
		return "tab"
	}
	return c
}
