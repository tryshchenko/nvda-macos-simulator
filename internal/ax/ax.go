// Package ax is a browser-neutral snapshot of a page: the computed accessibility
// tree joined to the DOM elements, styles and geometry behind it.
//
// It contains data only. internal/browser fills it from CDP and everything above
// reads it, so the semantic layers can be tested without a browser.
package ax

import (
	"maps"
	"slices"
	"strconv"
	"strings"
)

// ID identifies a node for the life of a session. IDs survive across snapshots of
// the same document and are never reused.
type ID int

// Rect is a box in CSS pixels, relative to the top-level document.
type Rect struct {
	X, Y, W, H float64
}

// Empty reports whether the box has no area.
func (r Rect) Empty() bool { return r.W <= 0 || r.H <= 0 }

// Element is a DOM node: an element, or a text node (Tag "#text").
type Element struct {
	ID       ID
	Tag      string // lower case; "#text", "#document", "::before" ...
	Text     string // text node data
	Attrs    map[string]string
	Styles   map[string]string // nil when not rendered
	Bounds   Rect
	Rendered bool
	// Clickable: the element has a click handler or native activation.
	Clickable bool
	// ShadowRoot is "open", "closed" or "user-agent" on shadow root nodes.
	ShadowRoot string
	Parent     *Element
	Children   []*Element
}

// Attr returns an attribute value, or "".
func (e *Element) Attr(name string) string {
	if e == nil {
		return ""
	}
	return e.Attrs[name]
}

// HasAttr reports whether the attribute is present.
func (e *Element) HasAttr(name string) bool {
	if e == nil {
		return false
	}
	_, ok := e.Attrs[name]
	return ok
}

// Style returns a computed style, or "".
func (e *Element) Style(name string) string {
	if e == nil {
		return ""
	}
	return e.Styles[name]
}

// Lang is the language in effect at the element.
func (e *Element) Lang() string {
	for ; e != nil; e = e.Parent {
		if l, ok := e.Attrs["lang"]; ok {
			return l
		}
	}
	return ""
}

// InnerText concatenates the text below the element.
func (e *Element) InnerText() string {
	if e == nil {
		return ""
	}
	var b strings.Builder
	var walk func(e *Element)
	walk = func(e *Element) {
		b.WriteString(e.Text)
		for _, c := range e.Children {
			walk(c)
		}
	}
	walk(e)
	return b.String()
}

// NameFrom says where an accessible name or description came from. Values follow
// Chromium's "name-from" vocabulary.
type NameFrom string

const (
	FromNone           NameFrom = ""
	FromAttribute      NameFrom = "attribute"
	FromExplicitEmpty  NameFrom = "attribute-explicitly-empty"
	FromCaption        NameFrom = "caption"
	FromContents       NameFrom = "contents"
	FromPlaceholder    NameFrom = "placeholder"
	FromRelatedElement NameFrom = "related-element"
	FromTitle          NameFrom = "tooltip"
	FromValue          NameFrom = "value"
)

// Node is one node of the computed accessibility tree.
type Node struct {
	ID         ID
	Ignored    bool
	ChromeRole int    // ax::mojom::Role
	Role       string // CDP role name
	Name       string
	HasName    bool
	NameFrom   NameFrom
	// LabelIDs are the DOM nodes the name was taken from, for related-element names.
	LabelIDs    []ID
	Description string
	Value       string
	HasValue    bool
	Props       map[string]string
	Relations   map[string][]ID
	DOM         *Element
	FrameID     string
	Parent      *Node
	Children    []*Node
}

// Prop returns a CDP accessibility property, or "".
func (n *Node) Prop(name string) string { return n.Props[name] }

// Is reports whether a boolean property is set.
func (n *Node) Is(name string) bool { return n.Props[name] == "true" }

// Frame describes one document in the snapshot.
type Frame struct {
	ID          string
	URL         string
	CrossOrigin bool // rendered in another process
}

// Tree is a snapshot of a whole page, frames included.
type Tree struct {
	// Seq increases with every snapshot in a session.
	Seq int
	// Document increases whenever the top-level document is replaced.
	Document int
	URL      string
	Title    string
	Root     *Node
	DOM      *Element
	Nodes    map[ID]*Node
	Elements map[ID]*Element
	Frames   []Frame
	Viewport Rect // visible area in page coordinates
	Content  Rect // whole scrollable area
	// Incomplete lists parts of the page that could not be read. Callers must
	// surface these instead of treating the missing content as absent.
	Incomplete []string
}

// Focus returns the node with DOM focus, searching the deepest frame, or nil.
func (t *Tree) Focus() *Node {
	var best *Node
	depth := -1
	var walk func(n *Node, d int)
	walk = func(n *Node, d int) {
		if n.Is("focused") && d >= depth {
			best, depth = n, d
		}
		for _, c := range n.Children {
			walk(c, d+1)
		}
	}
	if t != nil && t.Root != nil {
		walk(t.Root, 0)
	}
	return best
}

// Path is a short, readable CSS-like path for evidence in reports.
func (e *Element) Path() string {
	var parts []string
	for cur := e; cur != nil && len(parts) < 6; cur = cur.Parent {
		if strings.HasPrefix(cur.Tag, "#") {
			if cur.ShadowRoot != "" {
				parts = append(parts, "#shadow-root")
			}
			continue
		}
		if id := cur.Attr("id"); id != "" {
			parts = append(parts, cur.Tag+"#"+id)
			break
		}
		s := cur.Tag
		if cur.Parent != nil {
			same, idx := 0, 0
			for _, sib := range cur.Parent.Children {
				if sib.Tag == cur.Tag {
					same++
				}
				if sib == cur {
					idx = same
				}
			}
			if same > 1 {
				s += ":nth-of-type(" + strconv.Itoa(idx) + ")"
			}
		}
		parts = append(parts, s)
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return strings.Join(parts, " > ")
}

// Snippet renders the element's opening tag for evidence, truncated.
func (e *Element) Snippet() string {
	if e == nil {
		return ""
	}
	if e.Tag == "#text" {
		return truncate(strings.TrimSpace(e.Text), 120)
	}
	var b strings.Builder
	b.WriteString("<" + e.Tag)
	for _, k := range []string{"id", "class", "type", "name", "role", "href", "src", "alt", "title", "for", "tabindex"} {
		if v, ok := e.Attrs[k]; ok {
			b.WriteString(" " + k + `="` + truncate(v, 60) + `"`)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(e.Attrs)) {
		v := e.Attrs[k]
		if strings.HasPrefix(k, "aria-") && b.Len() < 240 {
			b.WriteString(" " + k + `="` + truncate(v, 60) + `"`)
		}
	}
	b.WriteString(">")
	return b.String()
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// Caret is the insertion point and selection in the focused editable element.
type Caret struct {
	// Field is set for <input> and <textarea>: Text is its value and the offsets
	// are in UTF-16 units within it.
	Field      bool   `json:"field"`
	Text       string `json:"text"`
	Start, End int
	// Node and Offset locate the caret inside rich text (contenteditable).
	Node   ID  `json:"-"`
	Offset int `json:"-"`
	// Selected is the selected text.
	Selected string `json:"selected"`
}
