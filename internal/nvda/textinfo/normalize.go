package textinfo

import (
	"net/url"
	"slices"
	"strings"

	"nvda-web/internal/ia2"
	"nvda-web/internal/nvda/aria"
	ct "nvda-web/internal/nvda/controltypes"
)

// roles ports IAccessibleHandler.IAccessibleRolesToNVDARoles for the roles Chromium uses.
var roles = map[ia2.Role]ct.Role{
	ia2.RoleSystemWindow: ct.RoleWindow, ia2.RoleSystemClient: ct.RolePane, ia2.RoleSystemTitlebar: ct.RoleTitlebar,
	ia2.RoleSystemDialog: ct.RoleDialog, ia2.RoleSystemPane: ct.RolePane, ia2.RoleSystemCheckbutton: ct.RoleCheckbox,
	ia2.RoleSystemRadiobutton: ct.RoleRadiobutton, ia2.RoleSystemStatictext: ct.RoleStatictext,
	ia2.RoleSystemText: ct.RoleEditabletext, ia2.RoleSystemPushbutton: ct.RoleButton, ia2.RoleSystemMenubar: ct.RoleMenubar,
	ia2.RoleSystemMenuitem: ct.RoleMenuitem, ia2.RoleSystemMenupopup: ct.RolePopupmenu, ia2.RoleSystemCombobox: ct.RoleCombobox,
	ia2.RoleSystemList: ct.RoleList, ia2.RoleSystemListitem: ct.RoleListitem, ia2.RoleSystemGraphic: ct.RoleGraphic,
	ia2.RoleSystemHelpballoon: ct.RoleHelpballoon, ia2.RoleSystemTooltip: ct.RoleTooltip, ia2.RoleSystemLink: ct.RoleLink,
	ia2.RoleSystemOutline: ct.RoleTreeview, ia2.RoleSystemOutlineitem: ct.RoleTreeviewitem, ia2.RoleSystemPagetab: ct.RoleTab,
	ia2.RoleSystemPagetablist: ct.RoleTabcontrol, ia2.RoleSystemSlider: ct.RoleSlider, ia2.RoleSystemProgressbar: ct.RoleProgressbar,
	ia2.RoleSystemScrollbar: ct.RoleScrollbar, ia2.RoleSystemStatusbar: ct.RoleStatusbar, ia2.RoleSystemTable: ct.RoleTable,
	ia2.RoleSystemCell: ct.RoleTablecell, ia2.RoleSystemColumn: ct.RoleTablecolumn, ia2.RoleSystemRow: ct.RoleTablerow,
	ia2.RoleSystemToolbar: ct.RoleToolbar, ia2.RoleSystemColumnheader: ct.RoleTablecolumnheader,
	ia2.RoleSystemRowheader: ct.RoleTablerowheader, ia2.RoleSystemSplitbutton: ct.RoleSplitbutton,
	ia2.RoleSystemButtondropdown: ct.RoleDropdownbutton, ia2.RoleSystemSeparator: ct.RoleSeparator,
	ia2.RoleSystemDocument: ct.RoleDocument, ia2.RoleSystemAnimation: ct.RoleAnimation, ia2.RoleSystemApplication: ct.RoleApplication,
	ia2.RoleSystemGrouping: ct.RoleGrouping, ia2.RoleSystemPropertypage: ct.RolePropertypage, ia2.RoleSystemAlert: ct.RoleAlert,
	ia2.RoleSystemBorder: ct.RoleBorder, ia2.RoleSystemCaret: ct.RoleCaret, ia2.RoleSystemDroplist: ct.RoleDroplist,
	ia2.RoleSystemButtonmenu: ct.RoleMenubutton, ia2.RoleSystemEquation: ct.RoleMath, ia2.RoleSystemSpinbutton: ct.RoleSpinbutton,
	ia2.RoleSystemWhitespace: ct.RoleWhitespace, ia2.RoleSystemClock: ct.RoleClock,
	ia2.RoleIA2Unknown: ct.RoleUnknown, ia2.RoleIA2Canvas: ct.RoleCanvas, ia2.RoleIA2Caption: ct.RoleCaption,
	ia2.RoleIA2CheckMenuItem: ct.RoleCheckmenuitem, ia2.RoleIA2ColorChooser: ct.RoleColorchooser,
	ia2.RoleIA2DateEditor: ct.RoleDateeditor, ia2.RoleIA2EmbeddedObject: ct.RoleEmbeddedobject, ia2.RoleIA2Endnote: ct.RoleEndnote,
	ia2.RoleIA2Footer: ct.RoleFooter, ia2.RoleIA2Footnote: ct.RoleFootnote, ia2.RoleIA2Form: ct.RoleForm,
	ia2.RoleIA2Frame: ct.RoleFrame, ia2.RoleIA2Header: ct.RoleHeader, ia2.RoleIA2Heading: ct.RoleHeading,
	ia2.RoleIA2ImageMap: ct.RoleImagemap, ia2.RoleIA2InternalFrame: ct.RoleInternalframe, ia2.RoleIA2Label: ct.RoleLabel,
	ia2.RoleIA2Note: ct.RoleNote, ia2.RoleIA2Paragraph: ct.RoleParagraph, ia2.RoleIA2RadioMenuItem: ct.RoleRadiomenuitem,
	ia2.RoleIA2RedundantObject: ct.RoleRedundantobject, ia2.RoleIA2Section: ct.RoleSection, ia2.RoleIA2TextFrame: ct.RoleTextframe,
	ia2.RoleIA2ToggleButton: ct.RoleTogglebutton, ia2.RoleIA2ContentDeletion: ct.RoleDeletedContent,
	ia2.RoleIA2ContentInsertion: ct.RoleInsertedContent, ia2.RoleIA2BlockQuote: ct.RoleBlockquote,
	ia2.RoleIA2Landmark: ct.RoleLandmark, ia2.RoleIA2Mark: ct.RoleMarkedContent, ia2.RoleIA2Comment: ct.RoleComment,
	ia2.RoleIA2Suggestion: ct.RoleSuggestion,
}

var msaaStates = []struct {
	bit   uint32
	state ct.State
}{
	{ia2.StateTraversed, ct.StateVisited}, {ia2.StateUnavailable, ct.StateUnavailable}, {ia2.StateFocused, ct.StateFocused},
	{ia2.StateSelected, ct.StateSelected}, {ia2.StateBusy, ct.StateBusy}, {ia2.StatePressed, ct.StatePressed},
	{ia2.StateChecked, ct.StateChecked}, {ia2.StateMixed, ct.StateHalfchecked}, {ia2.StateReadonly, ct.StateReadonly},
	{ia2.StateExpanded, ct.StateExpanded}, {ia2.StateCollapsed, ct.StateCollapsed}, {ia2.StateOffscreen, ct.StateOffscreen},
	{ia2.StateInvisible, ct.StateInvisible}, {ia2.StateLinked, ct.StateLinked}, {ia2.StateHaspopup, ct.StateHaspopup},
	{ia2.StateProtected, ct.StateProtected}, {ia2.StateSelectable, ct.StateSelectable}, {ia2.StateFocusable, ct.StateFocusable},
	{ia2.StateMultiselectable, ct.StateMultiselectable},
}

var ia2States = []struct {
	bit   uint32
	state ct.State
}{
	{ia2.State2Required, ct.StateRequired}, {ia2.State2Defunct, ct.StateDefunct}, {ia2.State2InvalidEntry, ct.StateInvalidEntry},
	{ia2.State2Modal, ct.StateModal}, {ia2.State2SupportsAutocompletion, ct.StateAutocomplete},
	{ia2.State2MultiLine, ct.StateMultiline}, {ia2.State2Editable, ct.StateEditable}, {ia2.State2Checkable, ct.StateCheckable},
}

// BufferRole ports the early role overrides in GeckoVBufBackend_t::fillVBuf.
func BufferRole(a *ia2.Accessible) ia2.Role {
	switch {
	case a.Role == ia2.RoleSystemOutline && strings.Contains(a.Attrs["xml-roles"], "treegrid"):
		return ia2.RoleSystemTable
	case a.Role == ia2.RoleSystemEquation && a.Attrs["tag"] == "img":
		return ia2.RoleSystemGraphic
	}
	return a.Role
}

// Normalize ports _normalizeControlField of Gecko_ia2_TextInfo and ChromeVBufTextInfo:
// it turns what the browser exposes into NVDA's roles, states and properties.
func Normalize(a *ia2.Accessible, docURL string) *ControlField {
	at := a.Attrs
	f := &ControlField{ID: a.ID, Acc: a, KeyboardShortcut: a.Shortcut, Level: at["level"]}
	f.Current = ct.ParseCurrent(at["current"])
	f.DescriptionFrom = at["description-from"]
	f.Description = a.Description
	f.ExplicitName = at["explicit-name"] == "true"
	f.RoleText = strings.TrimSpace(at["roledescription"])

	native := BufferRole(a)
	role, ok := roles[native]
	if !ok {
		role = ct.RoleUnknown
	}
	if strings.EqualFold(at["tag"], "blockquote") {
		role = ct.RoleBlockquote
	}
	state2 := a.State2
	if native == ia2.RoleSystemTable {
		state2 &^= ia2.State2Editable
	}
	var st ct.States
	for _, m := range msaaStates {
		if a.State&m.bit != 0 {
			st = st.With(m.state)
		}
	}
	for _, m := range ia2States {
		if state2&m.bit != 0 {
			st = st.With(m.state)
		}
	}
	role, st = ct.TransformRoleStates(role, st)
	if role == ct.RoleEditabletext && !st.Has(ct.StateFocusable) && !st.Has(ct.StateUnavailable) && !st.Has(ct.StateEditable) {
		role = ct.RoleStatictext
	}
	if slices.Contains(a.Actions, "click") {
		st = st.With(ct.StateClickable)
	}
	if s, ok := aria.SortStates[at["sort"]]; ok {
		st = st.With(s)
	}
	if role == ct.RoleLink {
		if !st.Has(ct.StateLinked) {
			role = ct.RoleTextframe
		} else if samePage(docURL, a.Value) {
			st = st.With(ct.StateInternalLink)
		}
	}
	xml := strings.Fields(at["xml-roles"])
	first := ""
	if len(xml) > 0 {
		first = xml[0]
	}
	for _, x := range xml {
		if _, ok := aria.LandmarkRoles[x]; ok {
			f.Landmark = x
			break
		}
	}
	if f.Landmark != "" && role != ct.RoleLandmark && f.Landmark != first {
		f.Landmark = ""
	}
	switch {
	case role == ct.RoleDocument && first == "article":
		role = ct.RoleArticle
	case role == ct.RoleGrouping && first == "figure":
		role = ct.RoleFigure
	case (role == ct.RoleLandmark || role == ct.RoleSection) && first == "region":
		role = ct.RoleRegion
	case first == "switch":
		role = ct.RoleSwitch
		st = st.Without(ct.StatePressed, ct.StateCheckable)
		if st.Has(ct.StateChecked) {
			st = st.Without(ct.StateChecked).With(ct.StateOn)
		}
	}
	if p, ok := aria.HasPopupStates[at["haspopup"]]; ok {
		st = st.Without(ct.StateHaspopup).With(p)
	}
	// ChromeVBufTextInfo._normalizeControlField
	if role == ct.RoleTogglebutton {
		st = st.Without(ct.StateCheckable)
	}
	if role == ct.RoleGrouping && strings.EqualFold(at["tag"], "figure") {
		role = ct.RoleFigure
	}
	f.Role, f.States = role, st
	if role == ct.RoleLandmark || role == ct.RoleRegion {
		f.AlwaysReportName = true
	}
	if len(a.Details) > 0 {
		f.HasDetails = true
		for _, t := range a.Details {
			f.DetailsRoles = append(f.DetailsRoles, detailsRole(t))
		}
	}
	for _, e := range a.ErrorMessage {
		f.ErrorMessage = strings.TrimSpace(TextFrom(e))
		break
	}
	return f
}

// detailsRole keeps only the roles NVDA names; everything else is plain "details".
func detailsRole(t *ia2.Accessible) ct.Role {
	switch r := roles[t.Role]; r {
	case ct.RoleComment, ct.RoleFootnote:
		return r
	}
	return ct.RoleUnknown
}

func samePage(doc, link string) bool {
	a, err1 := url.Parse(doc)
	b, err2 := url.Parse(link)
	if err1 != nil || err2 != nil || b.Fragment == "" {
		return false
	}
	a.Fragment, b.Fragment = "", ""
	return a.String() == b.String()
}

// TextFrom ports getTextFromIAccessible (useNewText=false).
func TextFrom(a *ia2.Accessible) string {
	var b strings.Builder
	got := false
	link := 0
	for _, r := range a.Text {
		if r != ia2.EmbeddedObject {
			b.WriteRune(r)
			got = got || strings.TrimSpace(string(r)) != ""
			continue
		}
		child := a.Links[link]
		link++
		if child.Attrs["live"] == "off" {
			continue
		}
		if s := TextFrom(child); strings.TrimSpace(s) != "" {
			b.WriteString(s)
			got = true
		}
	}
	if a.Text != "" {
		b.WriteByte(' ')
	}
	if !got {
		b.Reset()
		b.WriteString(a.Name)
		if a.Description != "" && a.Description != a.Name {
			b.WriteString(" " + a.Description)
		}
	}
	return b.String()
}
