// Package ia2 is an in-process IAccessible2 compatibility layer over a CDP snapshot.
//
// It reproduces what Chromium exposes to NVDA through MSAA and IAccessible2 on
// Windows: roles, states, object attributes, hypertext, relations, tables and
// actions. It is not a COM implementation. Behaviour that CDP cannot supply is
// absent here and listed in Capabilities; nothing is made up to fill a gap.
//
// Mappings follow Chromium's ui/accessibility/platform/ax_platform_node_{base,win}.cc.
package ia2

import (
	"fmt"
	"strings"
	"unicode/utf16"

	"nvda-web/internal/ax"
)

// EmbeddedObject marks the position of a child object in hypertext.
const EmbeddedObject = '￼'

func (r Role) String() string {
	if s, ok := roleNames[r]; ok {
		return s
	}
	return fmt.Sprintf("role(%d)", int(r))
}

// Accessible is the IAccessible2 view of one object.
type Accessible struct {
	Node *ax.Node
	ID   ax.ID

	Role   Role // IAccessible2::role, falling back to the MSAA role
	MSAA   Role // IAccessible::accRole
	State  uint32
	State2 uint32

	Name        string
	HasName     bool
	Description string
	Value       string
	Shortcut    string
	Locale      string
	// Attrs are the IAccessible2 object attributes.
	Attrs map[string]string
	// Actions are IAccessibleAction names.
	Actions []string

	// Text is the IAccessibleText content. Each EmbeddedObject character
	// corresponds, in order, to an entry of Links.
	Text  string
	Links []*Accessible
	// Runs are the IAccessibleText attribute runs, in order.
	Runs []TextRun

	Parent   *Accessible
	Children []*Accessible

	LabelledBy   []*Accessible
	DescribedBy  []*Accessible
	Details      []*Accessible
	DetailsFor   []*Accessible
	ErrorMessage []*Accessible
	Controls     []*Accessible
	ActiveDesc   *Accessible

	Table *Table
	Cell  *Cell

	// IAccessible2::groupPosition. Zero means not exposed.
	Level, SetSize, PosInSet int
}

// TextRun is a stretch of text sharing IAccessibleText attributes. Offsets count runes.
type TextRun struct {
	Start, End int
	Attrs      map[string]string
	// Source is the text object the run came from.
	Source ax.ID
}

// Table is the IAccessibleTable2 view of a table.
type Table struct {
	Rows, Cols int
	cells      map[[2]int]*Accessible
	Layout     bool
}

// CellAt returns the cell covering a zero-based coordinate, or nil.
func (t *Table) CellAt(row, col int) *Accessible { return t.cells[[2]int{row, col}] }

// Cell is the IAccessibleTableCell view of a cell. Coordinates are zero-based.
type Cell struct {
	Table                  *Accessible
	Row, Col               int
	RowSpan, ColSpan       int
	ariaCol                int // aria-colindex, explicit or implied by the previous cell
	ColHeaders, RowHeaders []*Accessible
}

// Tree is the platform tree for one snapshot.
type Tree struct {
	Source *ax.Tree
	Root   *Accessible
	ByID   map[ax.ID]*Accessible
	Focus  *Accessible
}

// Get returns the object for a DOM or accessibility node, or its nearest exposed
// ancestor, because ignored nodes have no platform object.
func (t *Tree) Get(id ax.ID) *Accessible {
	if a := t.ByID[id]; a != nil {
		return a
	}
	if n := t.Source.Nodes[id]; n != nil {
		for ; n != nil; n = n.Parent {
			if a := t.ByID[n.ID]; a != nil {
				return a
			}
		}
	}
	for e := t.Source.Elements[id]; e != nil; e = e.Parent {
		if a := t.ByID[e.ID]; a != nil {
			return a
		}
	}
	return nil
}

// Is reports whether an MSAA state is set.
func (a *Accessible) Is(state uint32) bool { return a.State&state != 0 }

// Is2 reports whether an IAccessible2 state is set.
func (a *Accessible) Is2(state uint32) bool { return a.State2&state != 0 }

// StateNames lists the set states for display.
func (a *Accessible) StateNames() []string {
	var out []string
	for _, s := range msaaStateNames {
		if a.State&s.bit != 0 {
			out = append(out, s.name)
		}
	}
	for _, s := range ia2StateNames {
		if a.State2&s.bit != 0 {
			out = append(out, s.name)
		}
	}
	return out
}

func (a *Accessible) chrome() ChromeRole { return ChromeRole(a.Node.ChromeRole) }

// Contains reports whether b is a or one of its descendants.
func (a *Accessible) Contains(b *Accessible) bool {
	for ; b != nil; b = b.Parent {
		if a == b {
			return true
		}
	}
	return false
}

// IsText reports whether the object is inlined into its parent's hypertext.
func (a *Accessible) IsText() bool { return isText(a.chrome()) }

// Build derives the platform tree from a snapshot.
func Build(t *ax.Tree) *Tree {
	b := &builder{out: &Tree{Source: t, ByID: map[ax.ID]*Accessible{}}}
	if t.Root == nil {
		return b.out
	}
	if roots := b.convert(t.Root, nil); len(roots) > 0 {
		b.out.Root = roots[0]
	}
	if f := t.Focus(); f != nil {
		b.out.Focus = b.out.Get(f.ID)
		if b.out.Focus != nil {
			// aria-activedescendant moves the platform focus to the active item.
			for _, id := range f.Relations["activedescendant"] {
				if d := b.out.ByID[id]; d != nil {
					b.out.Focus.ActiveDesc = d
					b.out.Focus = d
				}
			}
			b.out.Focus.State |= StateFocused | StateFocusable
		}
	}
	b.each(b.out.Root, b.relations)
	b.each(b.out.Root, b.activeDescendants)
	b.each(b.out.Root, b.tables)
	b.each(b.out.Root, b.groupPosition)
	b.each(b.out.Root, b.attributes)
	return b.out
}

type builder struct{ out *Tree }

func (b *builder) each(a *Accessible, f func(*Accessible)) {
	if a == nil {
		return
	}
	f(a)
	for _, c := range a.Children {
		b.each(c, f)
	}
}

// convert builds the platform objects for a node. Ignored nodes yield their children.
func (b *builder) convert(n *ax.Node, parent *Accessible) []*Accessible {
	// Chromium leaves row groups out of the platform tree.
	if n.Ignored || ChromeRole(n.ChromeRole) == CRRowGroup {
		var out []*Accessible
		for _, c := range n.Children {
			out = append(out, b.convert(c, parent)...)
		}
		return out
	}
	a := &Accessible{Node: n, ID: n.ID, Parent: parent, Attrs: map[string]string{}}
	b.out.ByID[n.ID] = a
	if !hiddenSubtree(n) {
		for _, c := range n.Children {
			a.Children = append(a.Children, b.convert(c, a)...)
		}
	}
	leaf := isLeaf(a)
	b.properties(a)
	b.hypertext(a, leaf)
	if leaf {
		b.each(a, func(d *Accessible) {
			if d != a {
				delete(b.out.ByID, d.ID)
			}
		})
		a.Children = nil
	}
	return []*Accessible{a}
}

// hiddenSubtree hides the options of a collapsed <select>, as Chromium does on Windows.
func hiddenSubtree(n *ax.Node) bool {
	return ChromeRole(n.ChromeRole) == CRComboBoxSelect && n.Prop("expanded") != "true"
}

func isText(r ChromeRole) bool {
	return r == CRStaticText || r == CRInlineTextBox || r == CRLineBreak
}

func isTextField(n *ax.Node) bool {
	switch ChromeRole(n.ChromeRole) {
	case CRTextField, CRSearchBox, CRTextFieldWithComboBox:
		return true
	case CRSpinButton:
		if n.DOM != nil && n.DOM.Tag == "input" {
			return true
		}
	}
	return isEditableRoot(n)
}

// isAtomicTextField is true for <input> and <textarea>, whose inner text is hidden.
func isAtomicTextField(n *ax.Node) bool {
	if !isTextField(n) || n.DOM == nil {
		return false
	}
	return n.DOM.Tag == "input" || n.DOM.Tag == "textarea"
}

// isEditableRoot is true for the outermost contenteditable element.
func isEditableRoot(n *ax.Node) bool {
	e := n.DOM
	if e == nil || !e.HasAttr("contenteditable") || e.Attr("contenteditable") == "false" {
		return false
	}
	for p := e.Parent; p != nil; p = p.Parent {
		if p.HasAttr("contenteditable") {
			return p.Attr("contenteditable") == "false"
		}
	}
	return true
}

// isLeaf ports AXNode::IsLeaf.
func isLeaf(a *Accessible) bool {
	if len(a.Children) == 0 || isText(a.chrome()) || isAtomicTextField(a.Node) {
		return true
	}
	if isTextField(a.Node) && a.Node.DOM != nil && a.Node.DOM.HasAttr("contenteditable") {
		return false
	}
	switch a.chrome() {
	case CRButton:
		// BrowserAccessibility::IsLeaf: a lone text child would be spoken twice.
		return len(a.Children) == 1 && a.Children[0].IsText()
	case CRImage:
		r := a.Node.DOM.Attr("role")
		return r == "img" || r == "image"
	case CRDocCover, CRGraphicsSymbol, CRMeter, CRScrollBar, CRSpinButton, CRSlider, CRSplitter, CRProgressIndicator:
		return true
	case CRCheckBox, CRListBoxOption, CRMath, CRMenuListOption, CRMenuItem, CRMenuItemCheckBox, CRMenuItemRadio,
		CRPopUpButton, CRToggleButton, CRRadioButton, CRSwitch, CRTab:
		if len(a.Children) > 2 || a.Node.Prop("editable") != "" {
			return false
		}
		for _, c := range a.Children {
			if !c.IsText() {
				return false
			}
		}
		return true
	}
	return false
}

// hypertext ports AXPlatformNodeBase::UpdateComputedHypertext.
func (b *builder) hypertext(a *Accessible, leaf bool) {
	if leaf {
		a.Text = leafText(a)
		if a.Text != "" {
			a.Runs = []TextRun{{0, len([]rune(a.Text)), textAttrs(a), a.ID}}
		}
		return
	}
	var sb strings.Builder
	pos := 0
	for _, c := range a.Children {
		if !c.IsText() {
			sb.WriteRune(EmbeddedObject)
			a.Links = append(a.Links, c)
			pos++
			continue
		}
		sb.WriteString(c.Text)
		n := len([]rune(c.Text))
		if n > 0 {
			a.Runs = append(a.Runs, TextRun{pos, pos + n, textAttrs(c), c.ID})
		}
		pos += n
	}
	a.Text = sb.String()
}

// leafText ports AXComputedNodeData::ComputeTextContentUTF8 for leaves.
func leafText(a *Accessible) string {
	n := a.Node
	if isTextField(n) && n.Value != "" {
		return n.Value
	}
	if isText(a.chrome()) || a.chrome() == CRListMarker {
		return n.Name
	}
	switch n.NameFrom {
	case ax.FromContents, ax.FromPlaceholder, ax.FromValue:
		return n.Name
	}
	return ""
}

// UTF16Len is the length of s in the units IAccessibleText uses.
func UTF16Len(s string) int { return len(utf16.Encode([]rune(s))) }
