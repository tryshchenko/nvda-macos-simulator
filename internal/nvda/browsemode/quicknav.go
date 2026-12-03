package browsemode

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"nvda-web/internal/ax"
	"nvda-web/internal/ia2"
	"nvda-web/internal/nvda/aria"
	ct "nvda-web/internal/nvda/controltypes"
	"nvda-web/internal/nvda/speech"
	"nvda-web/internal/nvda/textinfo"
	"nvda-web/internal/nvda/vbuf"
)

// quickKeys are NVDA's single-letter navigation keys.
var quickKeys = map[string]string{
	"h": "heading", "1": "heading1", "2": "heading2", "3": "heading3", "4": "heading4", "5": "heading5", "6": "heading6",
	"t": "table", "k": "link", "v": "visitedLink", "u": "unvisitedLink", "f": "formField", "l": "list", "i": "listItem",
	"b": "button", "e": "edit", "m": "frame", "s": "separator", "r": "radioButton", "c": "comboBox", "x": "checkBox",
	"g": "graphic", "q": "blockQuote", "n": "notLinkBlock", "d": "landmark", "o": "embeddedObject", "a": "annotation",
	"p": "textParagraph",
}

// itemNames are used in "no next ..." messages.
var itemNames = map[string]string{
	"visitedLink": "visited link", "unvisitedLink": "unvisited link", "formField": "form field", "listItem": "list item",
	"edit": "edit field", "radioButton": "radio button", "comboBox": "combo box", "checkBox": "check box",
	"blockQuote": "block quote", "embeddedObject": "embedded object", "textParagraph": "text paragraph",
	"clickable": "clickable element", "toggleButton": "toggle button", "menuItem": "menu item", "progressBar": "progress bar",
	"heading1": "heading at level 1", "heading2": "heading at level 2", "heading3": "heading at level 3",
	"heading4": "heading at level 4", "heading5": "heading at level 5", "heading6": "heading at level 6",
}

// readLine lists the types whose first line is read, instead of their whole content.
var readLine = map[string]bool{"table": true, "list": true, "edit": true, "frame": true, "landmark": true, "clickable": true, "notLinkBlock": true}

func word1(attr string, words ...string) func(*vbuf.Node) bool {
	return func(n *vbuf.Node) bool {
		for _, w := range strings.Fields(n.Accessible().Attrs[attr]) {
			if slices.Contains(words, w) {
				return true
			}
		}
		return false
	}
}

func role(rs ...ia2.Role) func(*vbuf.Node) bool {
	return func(n *vbuf.Node) bool { return slices.Contains(rs, textinfo.BufferRole(n.Accessible())) }
}

func anyOf(fs ...func(*vbuf.Node) bool) func(*vbuf.Node) bool {
	return func(n *vbuf.Node) bool {
		for _, f := range fs {
			if f(n) {
				return true
			}
		}
		return false
	}
}

func named(f func(*vbuf.Node) bool) func(*vbuf.Node) bool {
	return func(n *vbuf.Node) bool { return n.Field.Name != "" && f(n) }
}

func editable(n *vbuf.Node) bool { return n.Field.States.Has(ct.StateEditable) }

func editableRoot(n *vbuf.Node) bool {
	return editable(n) && (n.Parent() == nil || !editable(n.Parent()))
}

// matchers ports Gecko_ia2._searchableAttribsForNodeType.
var matchers = func() map[string]func(*vbuf.Node) bool {
	landmarks := []string{}
	for l := range aria.LandmarkRoles {
		landmarks = append(landmarks, l)
	}
	m := map[string]func(*vbuf.Node) bool{
		"heading": role(ia2.RoleIA2Heading),
		"table": func(n *vbuf.Node) bool {
			return n.Field.Role == ct.RoleTable && (n.Field.Table == nil || !n.Field.Table.Layout)
		},
		"link": func(n *vbuf.Node) bool {
			return n.Accessible().Role == ia2.RoleSystemLink && n.Accessible().Is(ia2.StateLinked)
		},
		"formField": anyOf(
			func(n *vbuf.Node) bool {
				return role(ia2.RoleSystemButtonmenu, ia2.RoleSystemCheckbutton, ia2.RoleSystemCombobox, ia2.RoleSystemList,
					ia2.RoleSystemOutline, ia2.RoleSystemPushbutton, ia2.RoleSystemRadiobutton, ia2.RoleSystemPagetab,
					ia2.RoleIA2ToggleButton)(n) && !n.Accessible().Is(ia2.StateReadonly)
			},
			func(n *vbuf.Node) bool { return role(ia2.RoleSystemCombobox, ia2.RoleSystemText)(n) && editable(n) },
			editableRoot),
		"list":        role(ia2.RoleSystemList),
		"listItem":    role(ia2.RoleSystemListitem),
		"button":      role(ia2.RoleSystemPushbutton, ia2.RoleSystemButtonmenu, ia2.RoleIA2ToggleButton),
		"edit":        anyOf(func(n *vbuf.Node) bool { return role(ia2.RoleSystemText)(n) && editable(n) }, editableRoot),
		"frame":       role(ia2.RoleIA2InternalFrame),
		"separator":   role(ia2.RoleSystemSeparator),
		"radioButton": role(ia2.RoleSystemRadiobutton),
		"comboBox":    role(ia2.RoleSystemCombobox),
		"checkBox":    anyOf(role(ia2.RoleSystemCheckbutton), word1("xml-roles", "switch")),
		"slider":      anyOf(role(ia2.RoleSystemSlider), word1("xml-roles", "slider")),
		"clickable":   func(n *vbuf.Node) bool { return slices.Contains(n.Accessible().Actions, "click") },
		"graphic":     role(ia2.RoleSystemGraphic),
		"blockQuote":  anyOf(role(ia2.RoleIA2BlockQuote), word1("tag", "blockquote")),
		"landmark":    anyOf(role(ia2.RoleIA2Landmark), word1("xml-roles", landmarks...), named(word1("xml-roles", "region"))),
		"article":     word1("xml-roles", "article"),
		"grouping":    named(anyOf(word1("xml-roles", "group", "radiogroup"), word1("tag", "fieldset"))),
		"embeddedObject": anyOf(word1("tag", "embed", "object", "applet", "audio", "video", "figure"),
			role(ia2.RoleSystemApplication, ia2.RoleSystemDialog)),
		"annotation":   role(ia2.RoleIA2ContentDeletion, ia2.RoleIA2ContentInsertion),
		"tab":          role(ia2.RoleSystemPagetab),
		"figure":       anyOf(word1("xml-roles", "figure"), word1("tag", "figure")),
		"menuItem":     role(ia2.RoleSystemButtonmenu, ia2.RoleSystemMenuitem),
		"toggleButton": role(ia2.RoleIA2ToggleButton),
		"progressBar":  role(ia2.RoleSystemProgressbar),
		"math":         role(ia2.RoleSystemEquation),
		"focusable":    func(n *vbuf.Node) bool { return n.Accessible().Is(ia2.StateFocusable) },
	}
	// CDP does not expose whether a link was visited, so every link counts as unvisited.
	m["unvisitedLink"] = m["link"]
	for l := '1'; l <= '6'; l++ {
		lvl := string(l)
		m["heading"+lvl] = func(n *vbuf.Node) bool { return m["heading"](n) && n.Field.Level == lvl }
	}
	return m
}()

// ItemTypes lists what QuickNav and Elements accept.
func ItemTypes() []string {
	out := []string{"notLinkBlock", "textParagraph"}
	for t := range matchers {
		out = append(out, t)
	}
	slices.Sort(out)
	return out
}

func itemName(t string) string {
	if n, ok := itemNames[t]; ok {
		return n
	}
	return t
}

// QuickNav moves to the next or previous item of a type and reads it.
func (r *Reader) QuickNav(ctx context.Context, item string, next bool) bool {
	d := r.cur
	if item == "textParagraph" || item == "notLinkBlock" {
		return r.blockNav(ctx, item, next)
	}
	match, ok := matchers[item]
	if !ok {
		r.message("Not supported in this document")
		return false
	}
	n := d.buf.Find(d.caret, next, match)
	if n == nil {
		dir := "next"
		if !next {
			dir = "previous"
		}
		r.message("no " + dir + " " + itemName(item))
		return false
	}
	s, e := n.Range()
	if readLine[item] {
		_, le := d.line(r.Config, s)
		e = min(e, le)
	}
	r.speak(s, e, speech.TextOptions{Reason: ct.ReasonQuickNav})
	if d.passThrough {
		d.passThrough = false
		r.reportMode()
	}
	r.setCaret(ctx, s)
	return true
}

// textParagraph is configDefaults.DEFAULT_TEXT_PARAGRAPH_REGEX. Go has no look-behind,
// so the preceding letter and the following space are matched as text.
var textParagraph = regexp.MustCompile(`[\p{L}\p{M}_]["”»)]?[.…]{1,3}["”»)]?(\[\d+\])*([\r\n \x{a0}]|$)|[?!]|[．！？：；]`)

// blockNav moves between blocks of text.
func (r *Reader) blockNav(ctx context.Context, item string, next bool) bool {
	d := r.cur
	n := d.buf.Len()
	want := func(s, e int) bool { return textParagraph.MatchString(d.buf.Slice(s, e)) }
	if item == "notLinkBlock" {
		want = func(s, e int) bool { return d.plainText(s, e) >= 30 }
	}
	s, e := d.buf.Line(d.caret, 0, true)
	for {
		if next {
			if e >= n {
				break
			}
			s, e = d.buf.Line(e, 0, true)
		} else {
			if s <= 0 {
				break
			}
			s, e = d.buf.Line(s-1, 0, true)
		}
		if want(s, e) {
			r.speak(s, e, speech.TextOptions{Reason: ct.ReasonQuickNav})
			r.setCaret(ctx, s)
			return true
		}
	}
	switch {
	case item == "notLinkBlock" && next:
		r.message("no more text after a block of links")
	case item == "notLinkBlock":
		r.message("no more text before a block of links")
	case next:
		r.message("no next text paragraph")
	default:
		r.message("no previous text paragraph")
	}
	return false
}

// plainText counts characters that are not in links.
func (d *document) plainText(s, e int) int {
	count := 0
	for at := s; at < e; at++ {
		inLink := false
		for n := d.buf.ControlAt(at); n != nil && !inLink; n = n.Parent() {
			inLink = n.Field.Role == ct.RoleLink
		}
		if !inLink {
			count++
		}
	}
	return count
}

// Element is an entry of the elements list.
type Element struct {
	ID    ax.ID  `json:"-"`
	Type  string `json:"type"`
	Label string `json:"label"`
	Level string `json:"level,omitempty"`
}

// Elements lists every item of a type, like NVDA's elements list (NVDA+F7).
func (r *Reader) Elements(item string) ([]Element, bool) {
	match, ok := matchers[item]
	if !ok {
		return nil, false
	}
	out := []Element{}
	r.cur.buf.Walk(func(n *vbuf.Node) {
		if n.Field.IsHidden || n.Field.ID == r.cur.root || !match(n) {
			return
		}
		s, e := n.Range()
		if s == e {
			return
		}
		out = append(out, Element{ID: n.Field.ID, Type: item, Label: r.label(item, n, strings.TrimSpace(r.cur.buf.Slice(s, e))), Level: n.Field.Level})
	})
	return out, true
}

// label ports TextInfoQuickNavItem._getLabelForProperties.
func (r *Reader) label(item string, n *vbuf.Node, content string) string {
	f := n.Field
	name := f.Name
	if name == "" {
		name = "Unlabeled"
	}
	states := strings.Join(ct.ProcessAndLabelStates(r.Config, f.Role, f.States, ct.ReasonFocus, f.States, 0), " ")
	var parts []string
	switch {
	case strings.HasPrefix(item, "heading"):
		return content
	case item == "landmark":
		parts = []string{f.Name, aria.LandmarkRoles[f.Landmark]}
		if f.Landmark == "" {
			parts[1] = f.Role.Label()
		}
	case item == "formField" && (f.Role == ct.RoleButton || f.Role == ct.RoleTogglebutton || f.Role == ct.RoleMenubutton):
		parts = []string{firstOf(content, name), f.Role.Label(), states}
	case item == "formField" || item == "edit" || item == "checkBox" || item == "radioButton" || item == "comboBox":
		parts = []string{name, f.Role.Label(), states, content}
		if f.Name == "" && content != "" && f.Role != ct.RoleEditabletext && f.Role != ct.RoleCombobox {
			parts = []string{content, f.Role.Label(), states}
		}
	case item == "link" || item == "button":
		parts = []string{firstOf(content, name), states}
	case item == "table" || item == "list" || item == "frame":
		return strings.TrimSpace(f.Name + " " + f.Role.Label())
	default:
		return firstOf(content, name)
	}
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), "; ")
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
