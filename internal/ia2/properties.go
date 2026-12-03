package ia2

import (
	"net/url"
	"slices"
	"strconv"
	"strings"

	"nvda-web/internal/ax"
)

func role(a *Accessible) (msaa, effective Role) {
	cr := a.chrome()
	if cr == CRRootWebArea && a.Parent != nil && a.Parent.chrome() == CRIframePresentational {
		return RoleSystemGrouping, RoleSystemGrouping
	}
	msaa, ok := chromeToMSAA[cr]
	if !ok {
		msaa = RoleSystemPane
	}
	i2 := chromeToIA2[cr]
	// Roles that depend on more than the Chromium role.
	switch cr {
	case CRPluginObject, CREmbeddedObject:
		msaa, i2 = RoleSystemClient, RoleIA2EmbeddedObject
		if len(a.Children) > 0 {
			msaa, i2 = RoleSystemGrouping, RoleIA2Section
		}
	case CRListMarker:
		msaa, i2 = RoleSystemStatictext, 0
		if len(a.Children) > 0 {
			msaa, i2 = RoleSystemGrouping, RoleIA2RedundantObject
		}
	case CRRow:
		msaa = RoleSystemRow
		for p := a.Parent; p != nil; p = p.Parent {
			if p.chrome() == CRTreeGrid {
				msaa = RoleSystemOutlineitem
				break
			}
		}
	case CRForm:
		i2 = RoleIA2Section
		if a.Node.HasName {
			i2 = RoleIA2Form
		}
	case CRCanvas:
		if !hasFallback(a.Node.DOM) {
			i2 = 0
		}
	case CRImage:
		i2 = 0
		if a.Node.DOM.HasAttr("usemap") {
			i2 = RoleIA2ImageMap
		}
	case CRDisclosureTriangle, CRDisclosureTriangleGrouped:
		i2 = 0 // IA2_ROLE_HEADING is behind a feature flag that is off by default
	}
	if i2 != 0 {
		return msaa, i2
	}
	return msaa, msaa
}

var readonlyByDefault = map[ChromeRole]bool{
	CRArticle: true, CRDefinition: true, CRDescriptionList: true, CRDocument: true, CRGraphicsDocument: true,
	CRImage: true, CRList: true, CRListItem: true, CRPdfRoot: true, CRProgressIndicator: true, CRRootWebArea: true,
	CRTerm: true, CRTimer: true, CRToolbar: true, CRTooltip: true,
}

var linkRoles = map[ChromeRole]bool{
	CRLink: true, CRDocBackLink: true, CRDocBiblioRef: true, CRDocGlossRef: true, CRDocNoteRef: true,
}

var rangeRoles = map[ChromeRole]bool{
	CRMeter: true, CRProgressIndicator: true, CRScrollBar: true, CRSlider: true, CRSpinButton: true, CRSplitter: true,
}

var controlRoles = map[ChromeRole]bool{
	CRButton: true, CRCheckBox: true, CRColorWell: true, CRComboBoxMenuButton: true, CRComboBoxSelect: true,
	CRDate: true, CRDateTime: true, CRDisclosureTriangle: true, CRDisclosureTriangleGrouped: true, CRInputTime: true,
	CRListBox: true, CRListGrid: true, CRMenuItem: true, CRMenuItemCheckBox: true, CRMenuItemRadio: true,
	CRMenuListOption: true, CRPopUpButton: true, CRRadioButton: true, CRSearchBox: true, CRSwitch: true, CRTab: true,
	CRTextField: true, CRTextFieldWithComboBox: true, CRToggleButton: true, CRTree: true, CRTreeGrid: true, CRTreeItem: true,
}

// checked returns the checked state and whether the object is checkable.
func checked(n *ax.Node) (string, bool) {
	for _, p := range []string{"checked", "pressed"} {
		if v, ok := n.Props[p]; ok {
			return v, true
		}
	}
	return "", false
}

func richlyEditable(n *ax.Node) bool { return n.Prop("editable") == "richtext" }

// properties fills the parts of IAccessible and IAccessible2 that depend on the node alone.
func (b *builder) properties(a *Accessible) {
	n, d, cr := a.Node, a.Node.DOM, a.chrome()
	a.MSAA, a.Role = role(a)
	a.Name, a.HasName = n.Name, n.HasName
	a.Description = n.Description
	a.Locale = d.Lang()
	if k := d.Attr("accesskey"); k != "" {
		a.Shortcut = "Alt+" + strings.ToLower(k)
	} else {
		a.Shortcut = n.Prop("keyshortcuts")
	}

	// --- value (GetValueAttributeAsBstr) ---
	switch {
	case cr == CRRootWebArea:
		a.Value = n.Prop("url")
	case linkRoles[cr]:
		a.Value = n.Prop("url")
		if a.Value == "" {
			a.Value = resolveURL(b.out.Source.URL, d.Attr("href"))
		}
	case rangeRoles[cr]:
		a.Value = n.Value
		if t := n.Prop("valuetext"); t != "" {
			a.Value = t
		}
	case controlRoles[cr]:
		a.Value = n.Value
	}

	// --- MSAA states (MSAAState) ---
	var s uint32
	set := func(cond bool, bits uint32) {
		if cond {
			s |= bits
		}
	}
	set((n.Is("busy") || d.Attr("aria-busy") == "true") && (cr != CRRootWebArea || len(a.Children) == 0), StateBusy)
	set(n.Prop("expanded") == "false", StateCollapsed)
	set(n.Is("expanded"), StateExpanded)
	set(n.Is("focusable"), StateFocusable)
	set(n.Is("focused"), StateFocused)
	if v := n.Prop("hasPopup"); v != "" && v != "false" {
		s |= StateHaspopup
	}
	set(linkRoles[cr] || inLink(a), StateLinked)
	set(n.Is("multiselectable"), StateMultiselectable|StateExtselectable)
	set(d.Attr("type") == "password" && d != nil && d.Tag == "input", StateProtected)
	_, selectable := n.Props["selected"]
	set(selectable, StateSelectable)
	set(n.Is("selected"), StateSelected)
	set(offscreen(b.out.Source, d), StateOffscreen)
	chk, checkable := checked(n)
	switch {
	case chk == "mixed":
		s |= StateMixed
	case chk == "true" && cr == CRToggleButton:
		s |= StatePressed
	case chk == "true" && cr == CRSwitch:
		s |= StatePressed | StateChecked
	case chk == "true":
		s |= StateChecked
	}
	switch {
	case n.Is("disabled"):
		s |= StateUnavailable
	case n.Is("readonly"), d.Attr("aria-readonly") == "true" && controlRoles[cr]:
		s |= StateReadonly
	case readonlyByDefault[cr] && !richlyEditable(n):
		s |= StateReadonly
	}
	set(cr == CRPluginObject || cr == CREmbeddedObject, StateUnavailable)
	if cr == CRProgressIndicator && !n.HasValue && n.Prop("valuetext") == "" {
		s |= StateMixed
		a.Value = "0"
	}
	a.State = s

	// --- IAccessible2 states (ComputeIA2State) ---
	s = State2Opaque
	set(checkable, State2Checkable)
	if v := n.Prop("invalid"); v != "" && v != "false" {
		s |= State2InvalidEntry
	}
	set(n.Is("required") || (d != nil && d.HasAttr("required") && controlRoles[cr]), State2Required)
	set(n.Prop("orientation") == "vertical", State2Vertical)
	set(n.Prop("orientation") == "horizontal", State2Horizontal)
	set(editable(n), State2Editable)
	if isTextField(n) {
		if n.Is("multiline") || (isEditableRoot(n) && n.Prop("multiline") == "") || (d != nil && d.Tag == "textarea") {
			s |= State2MultiLine
		} else {
			s |= State2SingleLine
		}
		s |= State2SelectableText
	}
	if v := n.Prop("autocomplete"); (v != "" && v != "none") || (d != nil && d.Tag == "input" && d.HasAttr("list")) {
		s |= State2SupportsAutocompletion
	}
	set(n.Is("modal"), State2Modal)
	if (cr == CRTreeItem || cr == CRListBoxOption) && n.Is("focusable") || cr == CRMenuListPopup || cr == CRMenuListOption {
		s &^= State2Editable
	}
	a.State2 = s

	a.Actions = actions(a)
}

// editable ports the kEditable state. Read-only fields have it too.
func editable(n *ax.Node) bool {
	return n.Prop("editable") != "" || (isAtomicTextField(n) && !n.Is("disabled"))
}

func hasFallback(canvas *ax.Element) bool {
	if canvas == nil {
		return false
	}
	for _, c := range canvas.Children {
		if c.Tag != "#text" || strings.TrimSpace(c.Text) != "" {
			return true
		}
	}
	return false
}

// inLink ports AXObject::IsLinked: images and text inside a link carry the linked state.
func inLink(a *Accessible) bool {
	if !isText(a.chrome()) && a.chrome() != CRImage {
		return false
	}
	for p := a.Node.DOM; p != nil; p = p.Parent {
		if (p.Tag == "a" || p.Tag == "area") && p.HasAttr("href") {
			return true
		}
	}
	return false
}

func offscreen(t *ax.Tree, d *ax.Element) bool {
	if d == nil || !d.Rendered || t.Viewport.Empty() {
		return false
	}
	b, v := d.Bounds, t.Viewport
	return b.X+b.W <= v.X || b.Y+b.H <= v.Y || b.X >= v.X+v.W || b.Y >= v.Y+v.H
}

// actions lists IAccessibleAction names. Only "click" matters to NVDA: it marks
// elements that respond to the mouse but have no inherently interactive role.
func actions(a *Accessible) []string {
	cr := a.chrome()
	switch {
	case linkRoles[cr]:
		return []string{"jump"}
	case cr == CRCheckBox || cr == CRSwitch || cr == CRMenuItemCheckBox:
		if a.Is(StateChecked) {
			return []string{"uncheck"}
		}
		return []string{"check"}
	case cr == CRRadioButton || cr == CRListBoxOption || cr == CRMenuListOption || cr == CRTab:
		return []string{"select"}
	case isTextField(a.Node):
		return []string{"activate"}
	case cr == CRComboBoxSelect || cr == CRPopUpButton:
		return []string{"open"}
	case cr == CRButton || cr == CRToggleButton || cr == CRDisclosureTriangle || cr == CRDisclosureTriangleGrouped || cr == CRMenuItem:
		return []string{"press"}
	// DevTools calls everything editable clickable, so a real click handler inside an
	// editable cannot be told apart and is not reported.
	case a.Node.DOM != nil && a.Node.DOM.Clickable && a.Node.Prop("editable") == "" && !isEditableRoot(a.Node) && !isText(cr) && cr != CRRootWebArea:
		return []string{"click"}
	}
	return nil
}

func resolveURL(base, ref string) string {
	if ref == "" {
		return ""
	}
	b, err := url.Parse(base)
	if err != nil {
		return ref
	}
	r, err := b.Parse(ref)
	if err != nil {
		return ref
	}
	return r.String()
}

var activeDescendantRoles = map[ChromeRole]bool{
	CRListBoxOption: true, CRMenuListOption: true, CRMenuItem: true, CRMenuItemCheckBox: true, CRMenuItemRadio: true,
	CRTab: true, CRTreeItem: true, CRRow: true, CRCell: true, CRGridCell: true, CRColumnHeader: true, CRRowHeader: true,
	CRRadioButton: true, CRCheckBox: true,
}

// activeDescendants ports AXNode::IsLikelyARIAActiveDescendant: items that
// aria-activedescendant can point to count as focusable.
func (b *builder) activeDescendants(a *Accessible) {
	d := a.Node.DOM
	if !activeDescendantRoles[a.chrome()] || d.Attr("role") == "" || d.Attr("id") == "" || a.Is(StateUnavailable) {
		return
	}
	for p := a.Parent; p != nil; p = p.Parent {
		if p.Node.DOM.HasAttr("aria-activedescendant") || b.controlledByCombo(p) {
			a.State |= StateFocusable
			return
		}
	}
}

func (b *builder) controlledByCombo(list *Accessible) bool {
	switch list.chrome() {
	case CRListBox, CRTree, CRGrid, CRTreeGrid, CRDialog:
	default:
		return false
	}
	for _, c := range b.out.ByID {
		if c.Node.DOM.HasAttr("aria-activedescendant") && (c.Role == RoleSystemCombobox || isTextField(c.Node)) &&
			slices.Contains(c.Controls, list) {
			return true
		}
	}
	return false
}

// relations links objects, and derives the reverse of aria-details.
func (b *builder) relations(a *Accessible) {
	get := func(ids []ax.ID) []*Accessible {
		var out []*Accessible
		for _, id := range ids {
			if t := b.out.Get(id); t != nil && !slices.Contains(out, t) {
				out = append(out, t)
			}
		}
		return out
	}
	r := a.Node.Relations
	a.LabelledBy = get(r["labelledby"])
	if len(a.LabelledBy) == 0 {
		a.LabelledBy = get(a.Node.LabelIDs)
	}
	a.DescribedBy = get(r["describedby"])
	a.Details = get(r["details"])
	a.Controls = get(r["controls"])
	a.ErrorMessage = get(r["errormessage"])
	for _, t := range a.Details {
		t.DetailsFor = append(t.DetailsFor, a)
	}
}

// attributes ports AXPlatformNodeBase::ComputeAttributes.
func (b *builder) attributes(a *Accessible) {
	n, d, at := a.Node, a.Node.DOM, a.Attrs
	put := func(k, v string) {
		if v != "" {
			at[k] = v
		}
	}
	if d != nil && !strings.HasPrefix(d.Tag, "#") {
		put("display", d.Style("display"))
		put("tag", d.Tag)
		put("id", d.Attr("id"))
		put("class", d.Attr("class"))
	}
	put("xml-roles", xmlRoles(a))
	if p := d.Attr("placeholder"); p != "" {
		put("placeholder", p)
	} else {
		put("placeholder", d.Attr("aria-placeholder"))
	}
	if v := n.Prop("autocomplete"); v != "none" {
		put("autocomplete", v)
	}
	put("roledescription", n.Prop("roledescription"))
	put("brailleroledescription", d.Attr("aria-brailleroledescription"))
	if a.Description != "" {
		from := descriptionFrom(a)
		put("description-from", from)
		if from == "aria-description" {
			put("description", a.Description)
		}
	}
	put("keyshortcuts", n.Prop("keyshortcuts"))
	put("level", n.Prop("level"))
	if a.Level > 0 {
		put("level", strconv.Itoa(a.Level))
	}
	if a.SetSize > 0 {
		put("setsize", strconv.Itoa(a.SetSize))
		put("posinset", strconv.Itoa(a.PosInSet))
	}
	if a.Is2(State2Checkable) {
		put("checkable", "true")
	}
	if len(a.Details) > 0 {
		var roles []string
		for _, t := range a.Details {
			roles = append(roles, detailsRole(t))
		}
		put("details-roles", strings.Join(roles, " "))
	}
	b.live(a)
	if a.HasName && n.NameFrom != ax.FromNone {
		put("name-from", string(n.NameFrom))
		if n.NameFrom != ax.FromContents {
			put("explicit-name", "true")
		}
		if n.NameFrom == ax.FromExplicitEmpty {
			delete(at, "name-from")
		}
	}
	if v := n.Prop("hasPopup"); v != "false" {
		put("haspopup", v)
	}
	put("current", d.Attr("aria-current"))
	if a.Table != nil && a.Table.Layout {
		put("layout-guess", "true")
	}
	if a.Table != nil {
		rows, cols := d.Attr("aria-rowcount"), d.Attr("aria-colcount")
		if (rows != "" && rows != strconv.Itoa(a.Table.Rows)) || (cols != "" && cols != strconv.Itoa(a.Table.Cols)) {
			put("rowcount", rows)
			put("colcount", cols)
		}
	}
	if c := a.Cell; c != nil {
		if c.ariaCol > 0 && c.ariaCol != c.Col+1 {
			put("colindex", strconv.Itoa(c.ariaCol))
		}
		rowIndex := d.Attr("aria-rowindex")
		for p := a.Parent; rowIndex == "" && p != nil && p != c.Table; p = p.Parent {
			rowIndex = p.Node.DOM.Attr("aria-rowindex")
		}
		if rowIndex != strconv.Itoa(c.Row+1) {
			put("rowindex", rowIndex)
		}
	}
	if cr := a.chrome(); cr == CRColumnHeader || cr == CRRowHeader {
		put("sort", d.Attr("aria-sort"))
	}
	if a.Role == RoleSystemGraphic {
		put("src", resolveURL(b.out.Source.URL, d.Attr("src")))
	}
	if v := d.Style("text-align"); v == "left" || v == "right" || v == "center" || v == "justify" {
		put("text-align", v)
	}
}

// live fills the live region attributes, including those inherited from a container.
func (b *builder) live(a *Accessible) {
	if v := a.Node.Prop("live"); v != "" {
		a.Attrs["live"] = v
		if at := a.Node.Prop("atomic"); at != "" {
			a.Attrs["atomic"] = at
		}
		if r := a.Node.Prop("relevant"); r != "" {
			a.Attrs["relevant"] = r
		}
		a.Attrs["container-live"] = v
		a.Attrs["container-relevant"] = a.Node.Prop("relevant")
		if a.Node.Is("atomic") {
			a.Attrs["container-atomic"] = "true"
		}
	}
	if a.Node.Is("busy") {
		a.Attrs["busy"] = "true"
		a.Attrs["container-busy"] = "true"
	}
	if a.Parent == nil || a.Parent.Attrs == nil {
		return
	}
	for _, k := range []string{"container-live", "container-relevant", "container-atomic", "container-busy"} {
		if _, own := a.Attrs[k]; own || (a.Attrs["live"] != "" && k != "container-busy") {
			continue
		}
		if v := a.Parent.Attrs[k]; v != "" {
			a.Attrs[k] = v
		}
	}
}

// landmarkXMLRoles are exposed as xml-roles even when the role is implicit.
var landmarkXMLRoles = map[ChromeRole]string{
	CRBanner: "banner", CRHeader: "banner", CRComplementary: "complementary", CRContentInfo: "contentinfo",
	CRFooter: "contentinfo", CRForm: "form", CRMain: "main", CRNavigation: "navigation", CRRegion: "region",
	CRSearch: "search",
}

func xmlRoles(a *Accessible) string {
	if r := strings.TrimSpace(a.Node.DOM.Attr("role")); r != "" {
		return strings.ToLower(r)
	}
	return landmarkXMLRoles[a.chrome()]
}

// descriptionFrom follows the precedence of Blink's description computation. CDP
// reports the description text but not its source.
func descriptionFrom(a *Accessible) string {
	d := a.Node.DOM
	switch {
	case len(a.Node.Relations["describedby"]) > 0:
		if len(a.DescribedBy) == 1 && a.DescribedBy[0].chrome() == CRTooltip {
			return "tooltip"
		}
		return "aria-describedby"
	case strings.TrimSpace(d.Attr("aria-description")) != "":
		return "aria-description"
	case d.Attr("title") != "":
		return "tooltip"
	case d != nil && d.Tag == "table":
		return "table-caption"
	case d != nil && d.Tag == "input":
		return "button-label"
	case d != nil && d.Tag == "ruby":
		return "ruby-annotation"
	}
	return ""
}

// detailsRole ports ComputeDetailsRoles: a fixed vocabulary, anything else is "*".
func detailsRole(t *Accessible) string {
	switch r := t.Node.DOM.Attr("role"); r {
	case "comment", "definition", "doc-footnote", "doc-endnote":
		return r
	}
	return "unknown"
}

// textAttrs ports the parts of ComputeTextAttributes that NVDA uses.
func textAttrs(a *Accessible) map[string]string {
	at := map[string]string{}
	e := a.Node.DOM
	if e != nil && e.Styles == nil {
		e = e.Parent
	}
	if w := e.Style("font-weight"); w == "bold" || (len(w) == 3 && w >= "600") {
		at["font-weight"] = "bold"
	}
	if e.Style("font-style") == "italic" {
		at["font-style"] = "italic"
	}
	if l := a.Node.DOM.Lang(); l != "" {
		at["language"] = l
	}
	for p := a.Node.DOM; p != nil; p = p.Parent {
		if v := p.Attr("aria-invalid"); v == "spelling" || v == "grammar" {
			at["invalid"] = v
			break
		}
	}
	return at
}

var setRoles = map[ChromeRole][]ChromeRole{
	CRListItem:         {CRList, CRDescriptionList},
	CRListBoxOption:    {CRListBox, CRListGrid},
	CRMenuListOption:   {CRMenuListPopup},
	CRMenuItem:         {CRMenu, CRMenuBar},
	CRMenuItemCheckBox: {CRMenu, CRMenuBar},
	CRMenuItemRadio:    {CRMenu, CRMenuBar},
	CRRadioButton:      {CRRadioGroup},
	CRTab:              {CRTabList},
	CRTreeItem:         {CRTree},
	CRArticle:          {CRFeed},
}

// groupPosition computes set size, position and level. CDP does not report the
// values Chromium computed, so this follows AXTree's ordered-set rules for the
// common cases: explicit ARIA values win, otherwise items are counted.
func (b *builder) groupPosition(a *Accessible) {
	d := a.Node.DOM
	if l, err := strconv.Atoi(a.Node.Prop("level")); err == nil && a.Role != RoleIA2Heading {
		a.Level = l
	}
	size, errSize := strconv.Atoi(d.Attr("aria-setsize"))
	pos, errPos := strconv.Atoi(d.Attr("aria-posinset"))
	containers, ordered := setRoles[a.chrome()]
	inTreeGrid := a.chrome() == CRRow && a.MSAA == RoleSystemOutlineitem
	if inTreeGrid {
		containers, ordered = []ChromeRole{CRTreeGrid}, true
	}
	if !ordered {
		return
	}
	if errSize == nil && errPos == nil {
		a.SetSize, a.PosInSet = size, pos
		return
	}
	var set *Accessible
	for p := a.Parent; p != nil && set == nil; p = p.Parent {
		if slices.Contains(containers, p.chrome()) {
			set = p
		}
	}
	name := d.Attr("name")
	nativeRadio := a.chrome() == CRRadioButton && d != nil && d.Tag == "input"
	if nativeRadio {
		if name == "" {
			a.SetSize, a.PosInSet = 1, 1
			return
		}
		set = b.out.Root
	}
	if set == nil {
		return
	}
	n, at := 0, 0
	var items []*Accessible
	var walk func(p *Accessible)
	walk = func(p *Accessible) {
		for _, c := range p.Children {
			same := setOf(c.chrome()) == setOf(a.chrome())
			if nativeRadio {
				same = c.chrome() == CRRadioButton && c.Node.DOM.Attr("name") == name
			}
			if same {
				items = append(items, c)
				if a.chrome() != CRTreeItem && !nativeRadio {
					continue
				}
			}
			if !nativeRadio && slices.Contains(containers, c.chrome()) {
				continue // a nested set counts its own items
			}
			walk(c)
		}
	}
	walk(set)
	// Hierarchical items only count siblings under the same parent item.
	start, end := 0, len(items)
	if a.chrome() == CRTreeItem || inTreeGrid {
		i := slices.Index(items, a)
		lvl := func(x *Accessible) int { v, _ := strconv.Atoi(x.Node.Prop("level")); return v }
		for start = i; start > 0 && lvl(items[start-1]) >= lvl(a); start-- {
		}
		for end = i + 1; end < len(items) && lvl(items[end]) >= lvl(a); end++ {
		}
		for _, x := range items[start:end] {
			if lvl(x) != lvl(a) {
				continue
			}
			n++
			if x == a {
				at = n
			}
		}
	} else {
		n, at = len(items), slices.Index(items, a)+1
	}
	if errSize == nil {
		n = size
	}
	if errPos == nil {
		at = pos
	}
	a.SetSize, a.PosInSet = n, at
}

// setOf groups roles that are counted together in one set.
func setOf(r ChromeRole) ChromeRole {
	if r == CRMenuItemCheckBox || r == CRMenuItemRadio {
		return CRMenuItem
	}
	return r
}
