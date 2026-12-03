package vbuf

import (
	"slices"
	"strings"
	"unicode"

	"nvda-web/internal/ax"
	"nvda-web/internal/ia2"
	ct "nvda-web/internal/nvda/controltypes"
	"nvda-web/internal/nvda/textinfo"
)

// emptyText keeps contentless but relevant objects reachable.
const emptyText = " "

// Render builds the virtual buffer for a document or dialog.
func Render(root *ia2.Accessible, docURL string) *Buffer {
	b := &Buffer{ByID: map[ax.ID]*Node{}, url: docURL}
	r := renderer{b: b, root: root}
	r.fill(root, nil, nil, context{})
	b.finish()
	return b
}

// RenderEditable renders rich text being edited. NVDA reads it through objects and not
// a buffer, which treats HTML lists as read-only (chromium.PresentationalList).
func RenderEditable(root *ia2.Accessible, docURL string) *Buffer {
	b := &Buffer{ByID: map[ax.ID]*Node{}, url: docURL}
	r := renderer{b: b, root: root, editing: true}
	r.fill(root, nil, nil, context{})
	b.finish()
	b.Walk(func(n *Node) { n.Field.ChildControls = 0 }) // only buffers know list sizes
	return b
}

type renderer struct {
	b       *Buffer
	root    *ia2.Accessible
	editing bool
}

type context struct {
	table                  *ia2.Accessible // set between a table and its cells
	presRow                string
	ignoreUnlabelledImages bool
}

func fold(s string) bool { return strings.TrimSpace(s) == "" }

// fill ports GeckoVBufBackend_t::fillVBuf.
func (r *renderer) fill(a *ia2.Accessible, parent, prev *Node, cx context) *Node {
	b := r.b
	if b.ByID[a.ID] != nil {
		return nil // protects against loops
	}
	f := textinfo.Normalize(a, b.url)
	node := &Node{Field: f}
	b.ByID[a.ID] = node
	if parent == nil {
		b.Root = node
	} else {
		b.insert(parent, prev, node)
	}
	prev = nil
	role, at := textinfo.BufferRole(a), a.Attrs

	switch d, ok := at["display"]; {
	case a.Is2(ia2.State2MultiLine):
		node.IsBlock = true
	case ok:
		node.IsBlock = d != "inline" && d != "inline-block" && d != "inline-flex"
	default:
		switch role {
		case ia2.RoleSystemTable, ia2.RoleSystemCell, ia2.RoleIA2Section, ia2.RoleSystemDocument,
			ia2.RoleIA2InternalFrame, ia2.RoleIA2Unknown, ia2.RoleSystemSeparator:
			node.IsBlock = true
		}
	}
	if a.Is(ia2.StateFocusable) && slices.Contains(strings.Fields(at["xml-roles"]), "presentation") {
		f.IsHidden = true
	}

	editable := role == ia2.RoleSystemText && (a.Is(ia2.StateFocusable) || a.Is(ia2.StateUnavailable)) || a.Is2(ia2.State2Editable)
	if role == ia2.RoleSystemTable {
		editable = false
	}
	inLink := a.Is(ia2.StateLinked)
	isRoot := a == r.root
	embeddedApp := role == ia2.RoleIA2EmbeddedObject ||
		(!isRoot && (role == ia2.RoleSystemApplication || role == ia2.RoleSystemDialog))
	neverInteractive := f.IsHidden ||
		(!editable && (isRoot || role == ia2.RoleSystemDocument || role == ia2.RoleIA2InternalFrame))
	interactive := !neverInteractive && (editable || inLink || a.Is(ia2.StateFocusable) || a.Is(ia2.StateUnavailable) ||
		embeddedApp || role == ia2.RoleSystemEquation)

	imgMap := role == ia2.RoleSystemGraphic && len(a.Children) > 0
	explicit := f.ExplicitName
	labelVisibleOnPage := func() bool {
		if len(a.LabelledBy) == 0 {
			return false
		}
		l := a.LabelledBy[0]
		return !l.Is(ia2.StateInvisible) && !fold(textinfo.TextFrom(l))
	}
	nameIsContent := embeddedApp || role == ia2.RoleSystemLink || role == ia2.RoleSystemPushbutton ||
		role == ia2.RoleIA2ToggleButton || role == ia2.RoleSystemMenuitem || (role == ia2.RoleSystemGraphic && !imgMap) ||
		(role == ia2.RoleSystemText && !editable) || role == ia2.RoleIA2Heading || role == ia2.RoleSystemPagetab ||
		role == ia2.RoleSystemButtonmenu ||
		((role == ia2.RoleSystemCheckbutton || role == ia2.RoleSystemRadiobutton) && !labelVisibleOnPage())
	labelVisible := explicit && a.Name != "" && (!nameIsContent || role == ia2.RoleSystemTable) && labelVisibleOnPage()
	if explicit && !nameIsContent && role != ia2.RoleSystemTable && !labelVisible {
		f.AlwaysReportName = true
	}

	text := []rune(a.Text)
	unneededSpace := len(text) > 0 && !editable
	for _, c := range text {
		if c == '\n' || c == ia2.EmbeddedObject || !unicode.IsSpace(c) {
			unneededSpace = false
			break
		}
	}
	selectedOnly := role == ia2.RoleSystemList && !a.Is(ia2.StateReadonly) || role == ia2.RoleSystemOutline
	if tag := at["tag"]; r.editing && role == ia2.RoleSystemList && (tag == "ul" || tag == "ol" || tag == "dl") {
		selectedOnly = false
		f.States = f.States.With(ct.StateReadonly)
	}
	renderChildren := !(unneededSpace || role == ia2.RoleSystemCombobox || selectedOnly || embeddedApp ||
		role == ia2.RoleSystemEquation || (nameIsContent && explicit))

	if !neverInteractive && slices.Contains(a.Actions, "click") {
		interactive = true
	}

	prev = r.table(a, node, &cx, labelVisible)

	if imgMap && a.HasName {
		prev = b.addText(node, prev, a.Name)
	}
	if interactive && !cx.ignoreUnlabelledImages {
		cx.ignoreUnlabelledImages = a.HasName
	}

	value := a.Value
	switch {
	case renderChildren && len(text) > 0:
		prev = r.text(a, text, node, prev, cx)
	case renderChildren && len(a.Children) > 0:
		for _, c := range a.Children {
			if n := r.fill(c, node, prev, cx); n != nil {
				prev = n
			}
		}
	case selectedOnly:
		if item := selectedItem(a); item != nil {
			if n := r.fill(item, node, prev, cx); n != nil {
				prev = n
			}
		}
	case role == ia2.RoleSystemCombobox:
		if len(a.Children) > 0 && a.Children[0].Role == ia2.RoleSystemText && a.Children[0].Is(ia2.StateFocusable) {
			if n := r.fill(a.Children[0], node, prev, cx); n != nil {
				prev = n
			}
		} else if value != "" {
			prev = b.addText(node, prev, value)
		}
	case role == ia2.RoleSystemGraphic:
		switch {
		case a.Name != "":
			prev = b.addText(node, prev, a.Name)
		case a.HasName || cx.ignoreUnlabelledImages:
			interactive = false
		case interactive:
			if inLink && value != "" {
				prev = b.addText(node, prev, NameForURL(value))
			} else if src := at["src"]; src != "" {
				prev = b.addText(node, prev, NameForURL(src))
			}
		}
	case role == ia2.RoleSystemProgressbar && a.Is(ia2.StateMixed):
		prev = b.addText(node, prev, emptyText)
	case !nameIsContent && value != "":
		prev = b.addText(node, prev, value)
	}

	if !editable && (nameIsContent || role == ia2.RoleIA2Section || role == ia2.RoleIA2TextFrame) && !usefulContent(b, node) {
		if a.HasName {
			b.addText(node, nil, a.Name)
		} else if role == ia2.RoleSystemLink && value != "" {
			b.addText(node, nil, NameForURL(value))
		}
	}
	if node.length == 0 {
		switch role {
		case ia2.RoleSystemCell, ia2.RoleSystemRowheader, ia2.RoleSystemColumnheader, ia2.RoleIA2Unknown:
			prev = b.addText(node, prev, emptyText)
			node.IsBlock = false
		}
	}
	if node.length == 0 && (interactive || role == ia2.RoleSystemSeparator || a.Name != "" || a.Description != "") {
		b.addText(node, prev, emptyText)
	}

	if !nameIsContent && a.HasName {
		f.Name = a.Name
		if explicit && len(a.LabelledBy) > 0 {
			if l := b.ByID[a.LabelledBy[0].ID]; l != nil && node.Contains(l) {
				f.LabelledByContent = true
			}
		}
	}
	return node
}

// text renders hypertext: runs of text interleaved with embedded objects.
func (r *renderer) text(a *ia2.Accessible, text []rune, node, prev *Node, cx context) *Node {
	link := 0
	run := func(i int) (ia2.TextRun, int) {
		for _, t := range a.Runs {
			if i >= t.Start && i < t.End {
				return t, t.End
			}
		}
		return ia2.TextRun{}, len(text)
	}
	for i := 0; i < len(text); {
		if text[i] == ia2.EmbeddedObject && link < len(a.Links) {
			if n := r.fill(a.Links[link], node, prev, cx); n != nil {
				prev = n
			}
			link++
			i++
			continue
		}
		t, end := run(i)
		j := i + 1
		for j < end && j < len(text) && text[j] != ia2.EmbeddedObject {
			j++
		}
		if n := r.b.addText(node, prev, string(text[i:j])); n != nil {
			n.Source = t.Source
			n.SourceOffset += i - t.Start
			n.Format = format(t.Attrs)
			prev = n
		}
		i = j
	}
	return prev
}

func format(at map[string]string) textinfo.FormatField {
	return textinfo.FormatField{
		InvalidSpelling: at["invalid"] == "spelling", InvalidGrammar: at["invalid"] == "grammar",
		Bold: at["font-weight"] == "bold", Italic: at["font-style"] == "italic", Language: at["language"],
	}
}

// table fills table and cell attributes and renders the summary.
func (r *renderer) table(a *ia2.Accessible, node *Node, cx *context, labelVisible bool) *Node {
	at, f := a.Attrs, node.Field
	var prev *Node
	if c := a.Cell; c != nil {
		f.Table = &textinfo.TableField{
			ID: c.Table.ID, IsCell: true, Row: c.Row + 1, Col: c.Col + 1, RowSpan: c.RowSpan, ColSpan: c.ColSpan,
			PresCol: atoi(at["colindex"]), PresRow: atoi(at["rowindex"]),
		}
		if f.Table.PresRow == 0 {
			f.Table.PresRow = atoi(cx.presRow)
		}
		cx.table = nil
		cx.presRow = ""
		return nil
	}
	if cx.table != nil {
		if v := at["rowindex"]; v != "" {
			cx.presRow = v
		}
		return nil
	}
	if t := a.Table; t != nil {
		f.Table = &textinfo.TableField{
			ID: a.ID, Layout: t.Layout, Rows: t.Rows, Cols: t.Cols,
			PresRows: atoi(at["rowcount"]), PresCols: atoi(at["colcount"]),
		}
		if t.Rows > 0 || t.Cols > 0 {
			cx.table = a
		}
		if a.Description != "" {
			prev = r.b.addText(node, prev, a.Description)
		} else if a.HasName && !labelVisible {
			prev = r.b.addText(node, prev, a.Name)
		}
	}
	return prev
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// selectedItem ports getSelectedItem: the selected child, or the first.
func selectedItem(a *ia2.Accessible) *ia2.Accessible {
	for _, c := range a.Children {
		if c.Is(ia2.StateSelected) {
			return c
		}
	}
	if len(a.Children) > 0 {
		return a.Children[0]
	}
	return nil
}

func usefulContent(b *Buffer, n *Node) bool {
	if n.length == 0 {
		return false
	}
	if n.length > 3 {
		return true
	}
	for _, c := range n.plain() {
		if !unicode.IsSpace(c) && !isPrivate(c) {
			return true
		}
	}
	return false
}

func (n *Node) plain() []rune {
	if n.Field == nil {
		return n.Text
	}
	var out []rune
	for c := n.first; c != nil; c = c.next {
		out = append(out, c.plain()...)
	}
	return out
}

// finish fills attributes that depend on the finished buffer. NVDA computes these
// lazily, whenever it reads a field.
func (b *Buffer) finish() {
	b.Walk(func(n *Node) {
		f := n.Field
		f.IsBlock = n.IsBlock
		for c := n.first; c != nil; c = c.next {
			if c.length > 0 && c.first != nil {
				f.ChildControls++
			}
		}
		if f.Description != "" && string(n.plain()) == f.Description {
			f.DescriptionIsContent = true
		}
		if p := f.Acc.Attrs["placeholder"]; p != "" {
			if c := string(n.plain()); c == "" || c == " " {
				f.Placeholder = p
			}
		}
		if f.Table != nil && f.Table.IsCell {
			f.Table.RowHeader = b.headerText(f.ID, f.Acc.Cell.RowHeaders)
			f.Table.ColumnHeader = b.headerText(f.ID, f.Acc.Cell.ColHeaders)
		}
	})
}

func (b *Buffer) headerText(self ax.ID, cells []*ia2.Accessible) string {
	var out []string
	for _, c := range cells {
		if c.ID == self {
			continue // Chromium lists a header cell as its own header
		}
		if n := b.ByID[c.ID]; n != nil {
			out = append(out, string(n.plain()))
		}
	}
	return strings.Join(out, "\n")
}

// NameForURL ports getNameForURL, which labels unnamed links and images.
func NameForURL(url string) string {
	if url == "" {
		return ""
	}
	colon := strings.IndexByte(url, ':')
	if colon >= 0 && !strings.HasPrefix(url[colon:], "://") {
		if strings.HasPrefix(strings.ToLower(url), "data:image/") {
			return ""
		}
		return url[colon+1:]
	}
	path, anchor, hasAnchor := url, "", false
	if i := strings.LastIndexByte(path, '#'); i >= 0 {
		path, anchor, hasAnchor = path[:i], path[i+1:], true
	}
	query, hasQuery := "", false
	if i := strings.LastIndexByte(path, '?'); i >= 0 {
		path, query, hasQuery = path[:i], path[i+1:], true
	}
	strip := true
	if strings.HasSuffix(path, "/") {
		path, strip = path[:len(path)-1], false
	}
	start := strings.LastIndexByte(path, '/') + 1
	if colon >= 0 && start == colon+3 {
		strip = false // the host name is the last component
	}
	name := path[start:]
	if strip {
		if i := strings.LastIndexByte(name, '.'); i > 0 {
			name = name[:i]
		}
	}
	if hasQuery {
		name += " " + query
	}
	if hasAnchor {
		name += " " + anchor
	}
	if r := []rune(name); len(r) > 30 {
		name = string(r[:30]) + "…"
	}
	return name
}
