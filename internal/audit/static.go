package audit

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"nvda-web/internal/ax"
	"nvda-web/internal/ia2"
	"nvda-web/internal/nvda/vbuf"
)

// Static inspects a snapshot of a page.
func Static(t *ia2.Tree) []Finding {
	c := &checker{tree: t, open: "Open " + t.Source.URL}
	c.document()
	c.controls()
	c.structure()
	c.references()
	c.contrast()
	for _, m := range t.Source.Incomplete {
		c.add(Finding{Rule: "incomplete-page", Title: "Part of the page could not be read", Status: Unsupported, Severity: Moderate,
			Expected: "The whole page is checked", Observed: m})
	}
	return c.out
}

type checker struct {
	tree *ia2.Tree
	open string
	out  []Finding
}

func (c *checker) add(f Finding) {
	if f.Steps == nil {
		f.Steps = []string{c.open}
		if f.Element != nil {
			f.Steps = append(f.Steps, "Inspect "+f.Element.Path)
		}
	}
	c.out = append(c.out, f)
}

func (c *checker) all() []*ia2.Accessible {
	var out []*ia2.Accessible
	var walk func(a *ia2.Accessible)
	walk = func(a *ia2.Accessible) {
		if a == nil {
			return
		}
		out = append(out, a)
		for _, ch := range a.Children {
			walk(ch)
		}
	}
	walk(c.tree.Root)
	return out
}

func (c *checker) elements(f func(*ax.Element)) {
	var walk func(e *ax.Element)
	walk = func(e *ax.Element) {
		f(e)
		for _, ch := range e.Children {
			walk(ch)
		}
	}
	if c.tree.Source.DOM != nil {
		walk(c.tree.Source.DOM)
	}
}

func (c *checker) document() {
	if strings.TrimSpace(c.tree.Source.Title) == "" {
		c.add(Finding{Rule: "page-title", Title: "Page has no title", Status: Confirmed, Severity: Serious, WCAG: []string{"2.4.2"},
			Expected: "A title that describes the page", Observed: "NVDA has no title to announce when the page opens"})
	}
	c.elements(func(e *ax.Element) {
		switch e.Tag {
		case "html":
			if e.Parent != nil && e.Parent.Parent == nil && strings.TrimSpace(e.Attr("lang")) == "" {
				c.add(Finding{Rule: "page-language", Title: "Page language is not declared", Status: Confirmed, Severity: Serious,
					WCAG: []string{"3.1.1"}, Element: elementOf(e, nil),
					Expected: "<html lang> names the page's language", Observed: "No lang attribute, so speech may use the wrong language"})
			}
		case "meta":
			v := strings.ReplaceAll(strings.ToLower(e.Attr("content")), " ", "")
			if strings.EqualFold(e.Attr("name"), "viewport") && (strings.Contains(v, "user-scalable=no") || strings.Contains(v, "maximum-scale=1,") || strings.HasSuffix(v, "maximum-scale=1")) {
				c.add(Finding{Rule: "zoom-disabled", Title: "Zooming is restricted", Status: Suspected, Severity: Serious,
					WCAG: []string{"1.4.4"}, Element: elementOf(e, nil),
					Expected: "Text can be enlarged to 200%", Observed: "The viewport tag limits zoom: " + e.Attr("content")})
			}
		}
	})
}

// widgetRoles need an accessible name.
var widgetRoles = map[ia2.Role]string{
	ia2.RoleSystemPushbutton: "button", ia2.RoleIA2ToggleButton: "toggle button", ia2.RoleSystemButtonmenu: "menu button",
	ia2.RoleSystemLink: "link", ia2.RoleSystemCheckbutton: "check box", ia2.RoleSystemRadiobutton: "radio button",
	ia2.RoleSystemCombobox: "combo box", ia2.RoleSystemText: "edit field", ia2.RoleSystemSlider: "slider",
	ia2.RoleSystemSpinbutton: "spin button", ia2.RoleSystemMenuitem: "menu item", ia2.RoleSystemPagetab: "tab",
	ia2.RoleSystemDialog: "dialog", ia2.RoleSystemGraphic: "image", ia2.RoleIA2InternalFrame: "frame",
}

// innerTitle finds a title attribute on a descendant of a control.
func innerTitle(a *ia2.Accessible) string {
	for _, k := range a.Children {
		if d := k.Node.DOM; d != nil && strings.TrimSpace(d.Attr("title")) != "" {
			return strings.TrimSpace(d.Attr("title"))
		}
		if t := innerTitle(k); t != "" {
			return t
		}
	}
	return ""
}

func (c *checker) controls() {
	for _, a := range c.all() {
		d := a.Node.DOM
		kind, ok := widgetRoles[a.Role]
		if a.Role == ia2.RoleSystemText && !a.Is(ia2.StateFocusable) {
			ok = false
		}
		name := strings.TrimSpace(a.Name)
		if ok && name == "" {
			switch {
			case a.Role == ia2.RoleSystemGraphic:
				if !a.HasName && !hasNamedAncestor(a) && d != nil && (d.Tag == "img" || d.Attr("role") == "img") {
					c.add(Finding{Rule: "image-name", Title: "Image has no text alternative", Status: Confirmed, Severity: Serious,
						WCAG: []string{"1.1.1"}, Element: elementOf(d, a),
						Expected: `alt text, or alt="" if the image is decorative`, Observed: "NVDA skips the image, or reads its file name when it is a control"})
				}
			case a.Role == ia2.RoleIA2InternalFrame || a.Role == ia2.RoleSystemDialog:
				c.add(Finding{Rule: "container-name", Title: upper(kind) + " has no accessible name", Status: Confirmed, Severity: Moderate,
					WCAG: []string{"4.1.2"}, Element: elementOf(d, a),
					Expected: "A name that says what the " + kind + " is for", Observed: fmt.Sprintf("Announced only as %q", kind)})
			default:
				crit, sev := []string{"4.1.2"}, Critical
				if a.Role == ia2.RoleSystemLink {
					crit = []string{"2.4.4", "4.1.2"}
				}
				if a.Role == ia2.RoleSystemText || a.Role == ia2.RoleSystemCombobox {
					crit = []string{"1.3.1", "3.3.2", "4.1.2"}
				}
				status, observed := Confirmed, fmt.Sprintf("Announced only as %q", kind)
				if a.Role == ia2.RoleSystemLink && a.Value != "" {
					observed = fmt.Sprintf("NVDA falls back to reading the address: %q", vbuf.NameForURL(a.Value))
				}
				if tip := innerTitle(a); tip != "" {
					// The name computation standard counts this title; Chromium does not.
					status = Suspected
					observed += fmt.Sprintf(". Chromium ignores the title %q on an element inside it", tip)
				}
				c.add(Finding{Rule: "control-name", Title: upper(kind) + " has no accessible name", Status: status, Severity: sev,
					WCAG: crit, Element: elementOf(d, a),
					Expected: "A name that says what the " + kind + " does", Observed: observed})
			}
		}
		if ok && name != "" && a.Node.NameFrom == ax.FromPlaceholder {
			c.add(Finding{Rule: "placeholder-label", Title: "Field is labelled only by its placeholder", Status: Suspected, Severity: Moderate,
				WCAG: []string{"3.3.2"}, Element: elementOf(d, a),
				Expected: "A persistent label", Observed: fmt.Sprintf("The label %q disappears once text is entered", name)})
		}
		if a.Is2(ia2.State2InvalidEntry) && len(a.ErrorMessage) == 0 && a.Description == "" && a.Is(ia2.StateFocusable) {
			c.add(Finding{Rule: "error-association", Title: "Invalid field has no associated error message", Status: Suspected, Severity: Serious,
				WCAG: []string{"3.3.1"}, Element: elementOf(d, a),
				Expected: "The error is linked with aria-describedby or aria-errormessage", Observed: `NVDA says "invalid entry" without saying why`})
		}
		if slices.Contains(a.Actions, "click") && !a.Is(ia2.StateFocusable) && !containsFocusable(a) && !insideFocusable(a) && a.Node.DOM.Style("cursor") == "pointer" {
			c.add(Finding{Rule: "mouse-only", Title: "Clickable element cannot be reached with the keyboard", Status: Suspected, Severity: Critical,
				WCAG: []string{"2.1.1", "4.1.2"}, Element: elementOf(d, a),
				Expected: "A native control, or a role, tabindex and key handling", Observed: `It reacts to the mouse but is not focusable; NVDA says only "clickable"`})
		}
		if r := d.Attr("role"); r != "" && !a.Is(ia2.StateFocusable) && !a.Is(ia2.StateUnavailable) {
			switch strings.Fields(strings.ToLower(r) + " ")[0] {
			case "button", "link", "checkbox", "switch", "textbox", "combobox", "slider", "spinbutton":
				if !insideFocusable(a) {
					c.add(Finding{Rule: "role-not-focusable", Title: "Custom " + r + " is not focusable", Status: Confirmed, Severity: Critical,
						WCAG: []string{"2.1.1"}, Element: elementOf(d, a),
						Expected: "Controls can be reached with Tab", Observed: "role=" + r + " without a tabindex"})
				}
			}
		}
		if v, err := strconv.Atoi(d.Attr("tabindex")); err == nil && v > 0 {
			c.add(Finding{Rule: "positive-tabindex", Title: "Positive tabindex changes the focus order", Status: Suspected, Severity: Moderate,
				WCAG: []string{"2.4.3"}, Element: elementOf(d, a),
				Expected: "tabindex 0 or -1", Observed: fmt.Sprintf("tabindex=%d", v)})
		}
	}
}

func upper(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func hasNamedAncestor(a *ia2.Accessible) bool {
	for p := a.Parent; p != nil; p = p.Parent {
		if p.Is(ia2.StateFocusable) && p.Parent != nil {
			return strings.TrimSpace(p.Name) != ""
		}
	}
	return false
}

func insideFocusable(a *ia2.Accessible) bool {
	for p := a.Parent; p != nil && p.Parent != nil; p = p.Parent {
		if p.Is(ia2.StateFocusable) && p.Role != ia2.RoleSystemDocument {
			return true
		}
	}
	return false
}

func containsFocusable(a *ia2.Accessible) bool {
	for _, c := range a.Children {
		if c.Is(ia2.StateFocusable) || containsFocusable(c) {
			return true
		}
	}
	return false
}

func (c *checker) structure() {
	last, main := 0, 0
	headings := 0
	for _, a := range c.all() {
		switch a.Role {
		case ia2.RoleIA2Heading:
			headings++
			lvl, _ := strconv.Atoi(a.Attrs["level"])
			if strings.TrimSpace(a.Name) == "" {
				c.add(Finding{Rule: "empty-heading", Title: "Heading is empty", Status: Confirmed, Severity: Moderate, WCAG: []string{"1.3.1"},
					Element: elementOf(a.Node.DOM, a), Expected: "Headings have text", Observed: "NVDA stops on a heading with nothing to read"})
			}
			if last > 0 && lvl > last+1 {
				c.add(Finding{Rule: "heading-order", Title: fmt.Sprintf("Heading level jumps from %d to %d", last, lvl), Status: Manual, Severity: Minor,
					Element: elementOf(a.Node.DOM, a), Expected: "Levels reflect the structure of the page",
					Observed: "A skipped level can mean a missing section. This is advice, not a WCAG failure by itself"})
			}
			last = lvl
		case ia2.RoleIA2Landmark:
			if a.Attrs["xml-roles"] == "main" {
				main++
			}
		case ia2.RoleSystemTable:
			if a.Table != nil && !a.Table.Layout && a.Table.Rows > 1 && a.Table.Cols > 1 && !hasHeaders(a) {
				c.add(Finding{Rule: "table-headers", Title: "Data table has no header cells", Status: Suspected, Severity: Serious, WCAG: []string{"1.3.1"},
					Element: elementOf(a.Node.DOM, a), Expected: "Header cells are marked with <th>",
					Observed: "Moving between cells announces positions but no headers"})
			}
		}
	}
	if main == 0 && headings == 0 && c.tree.Root != nil {
		c.add(Finding{Rule: "bypass-blocks", Title: "No headings or main landmark", Status: Suspected, Severity: Moderate, WCAG: []string{"2.4.1"},
			Expected: "A way to jump to the main content", Observed: "Neither H nor D moves anywhere in browse mode"})
	}
}

func hasHeaders(t *ia2.Accessible) bool {
	for r := range t.Table.Rows {
		for k := range t.Table.Cols {
			if c := t.Table.CellAt(r, k); c != nil && (c.Role == ia2.RoleSystemColumnheader || c.Role == ia2.RoleSystemRowheader) {
				return true
			}
		}
	}
	return false
}

// references checks IDs used by ARIA, and focusable content hidden from screen readers.
func (c *checker) references() {
	ids := map[string]int{}
	c.elements(func(e *ax.Element) {
		if id := e.Attr("id"); id != "" {
			ids[id]++
		}
	})
	c.elements(func(e *ax.Element) {
		for _, at := range []string{"aria-labelledby", "aria-describedby", "aria-errormessage", "aria-details", "for"} {
			if at == "for" && e.Tag != "label" {
				continue
			}
			for _, id := range strings.Fields(e.Attr(at)) {
				if ids[id] == 0 && !inShadow(e) {
					crit := []string{"1.3.1"}
					if at == "aria-labelledby" {
						crit = []string{"4.1.2"}
					}
					c.add(Finding{Rule: "broken-reference", Title: at + " points to a missing element", Status: Confirmed, Severity: Serious,
						WCAG: crit, Element: elementOf(e, nil), Expected: "An element with id=" + id, Observed: "No such element on the page"})
				}
			}
		}
		if e.Attr("aria-hidden") == "true" && e.Rendered {
			if f := focusableIn(e); f != nil {
				c.add(Finding{Rule: "hidden-focus", Title: "Focusable element is hidden from screen readers", Status: Confirmed, Severity: Serious,
					WCAG: []string{"4.1.2"}, Element: elementOf(f, nil),
					Expected: "Nothing inside aria-hidden can receive focus", Observed: "Focus lands on something NVDA cannot describe"})
			}
		}
	})
}

func inShadow(e *ax.Element) bool {
	for ; e != nil; e = e.Parent {
		if e.ShadowRoot != "" {
			return true
		}
	}
	return false
}

func focusableIn(e *ax.Element) *ax.Element {
	if e.Rendered && e.Style("visibility") != "hidden" && e.Attr("tabindex") != "-1" && !e.HasAttr("disabled") && !e.HasAttr("inert") {
		switch e.Tag {
		case "a", "area":
			if e.HasAttr("href") {
				return e
			}
		case "button", "select", "textarea", "iframe":
			return e
		case "input":
			if e.Attr("type") != "hidden" {
				return e
			}
		}
		if e.HasAttr("tabindex") {
			return e
		}
	}
	for _, c := range e.Children {
		if f := focusableIn(c); f != nil {
			return f
		}
	}
	return nil
}

// --- contrast ------------------------------------------------------------------

type rgba struct{ r, g, b, a float64 }

func parseColor(s string) (rgba, bool) {
	s = strings.TrimSpace(s)
	i, j := strings.IndexByte(s, '('), strings.IndexByte(s, ')')
	if !strings.HasPrefix(s, "rgb") || i < 0 || j < 0 {
		return rgba{}, false
	}
	p := strings.FieldsFunc(s[i+1:j], func(r rune) bool { return r == ',' || r == ' ' || r == '/' })
	v := [4]float64{0, 0, 0, 1}
	for k := 0; k < len(p) && k < 4; k++ {
		f, err := strconv.ParseFloat(p[k], 64)
		if err != nil {
			return rgba{}, false
		}
		v[k] = f
	}
	return rgba{v[0], v[1], v[2], v[3]}, len(p) >= 3
}

func (c rgba) over(b rgba) rgba {
	m := func(x, y float64) float64 { return x*c.a + y*(1-c.a) }
	return rgba{m(c.r, b.r), m(c.g, b.g), m(c.b, b.b), 1}
}

func (c rgba) luminance() float64 {
	f := func(v float64) float64 {
		v /= 255
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*f(c.r) + 0.7152*f(c.g) + 0.0722*f(c.b)
}

func ratio(a, b rgba) float64 {
	x, y := a.luminance(), b.luminance()
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}

func (c *checker) contrast() {
	unknown := 0
	seen := map[*ax.Element]bool{}
	c.elements(func(t *ax.Element) {
		e := t.Parent
		if t.Tag != "#text" || strings.TrimSpace(t.Text) == "" || !t.Rendered || t.Bounds.Empty() || e == nil || seen[e] ||
			e.Style("visibility") == "hidden" || t.Bounds.W <= 1 || t.Bounds.H <= 1 || !hasWord(t.Text) || clipped(t) {
			return
		}
		seen[e] = true
		for p := e; p != nil; p = p.Parent {
			if p.HasAttr("disabled") || p.Attr("aria-disabled") == "true" {
				return // inactive controls are exempt
			}
		}
		fg, ok := parseColor(t.Style("color"))
		if !ok {
			unknown++
			return
		}
		bg, known := background(e)
		if !known {
			unknown++
			return
		}
		got := ratio(fg.over(bg), bg)
		size, _ := strconv.ParseFloat(strings.TrimSuffix(t.Style("font-size"), "px"), 64)
		weight, _ := strconv.Atoi(t.Style("font-weight"))
		need := 4.5
		if size >= 24 || size >= 18.66 && weight >= 700 {
			need = 3
		}
		if got < need-0.005 {
			c.add(Finding{Rule: "contrast", Title: "Text contrast is too low", Status: Confirmed, Severity: Serious, WCAG: []string{"1.4.3"},
				Element:  &Element{Ref: Ref(e.ID), Path: e.Path(), HTML: e.Snippet(), Name: strings.TrimSpace(t.Text)},
				Expected: fmt.Sprintf("At least %.1f:1", need), Observed: fmt.Sprintf("%.2f:1 (%s on rgb(%.0f, %.0f, %.0f))", got, t.Style("color"), bg.r, bg.g, bg.b)})
		}
	})
	if unknown > 0 {
		c.add(Finding{Rule: "contrast-unknown", Title: "Contrast could not be computed for some text", Status: Manual, Severity: Minor, WCAG: []string{"1.4.3"},
			Expected: "Text is readable on its background", Observed: fmt.Sprintf("%d text elements are on images, gradients or transparent layers", unknown)})
	}
}

// hasWord reports whether s has anything to read; separators and brackets do not count.
func hasWord(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) })
}

// clipped reports whether text can never be seen where it is: it lies left of or above
// the page, or wholly outside an ancestor that hides its overflow. Pages do this to give
// icon buttons and images a text for screen readers.
func clipped(t *ax.Element) bool {
	b := t.Bounds
	if b.X+b.W <= 0 || b.Y+b.H <= 0 {
		return true
	}
	// Absolutely positioned boxes are only clipped from their containing block up.
	escaping := false
	for p := t.Parent; p != nil && p.Tag != "body" && p.Tag != "html"; p = p.Parent {
		pos := p.Style("position")
		if pos == "fixed" {
			return false
		}
		if escaping && (pos == "static" || pos == "") {
			continue
		}
		pb := p.Bounds
		if hides(p.Style("overflow-x")) && (b.X+b.W <= pb.X || b.X >= pb.X+pb.W) ||
			hides(p.Style("overflow-y")) && (b.Y+b.H <= pb.Y || b.Y >= pb.Y+pb.H) {
			return true
		}
		escaping = pos == "absolute"
	}
	return false
}

func hides(overflow string) bool { return overflow == "hidden" || overflow == "clip" }

// background blends the background colours behind an element. It gives up on images,
// gradients, opacity and positioned elements, whose backdrop the DOM does not determine.
func background(e *ax.Element) (rgba, bool) {
	var layers []rgba
	for p := e; p != nil; p = p.Parent {
		if len(p.Styles) == 0 {
			continue // documents and unrendered nodes paint nothing
		}
		if o := p.Style("opacity"); o != "" && o != "1" {
			return rgba{}, false
		}
		if im := p.Style("background-image"); im != "" && im != "none" {
			return rgba{}, false
		}
		if bg, ok := parseColor(p.Style("background-color")); ok && bg.a > 0 {
			layers = append(layers, bg)
			if bg.a == 1 {
				break
			}
		} else if !ok {
			return rgba{}, false
		}
		if pos := p.Style("position"); pos == "absolute" || pos == "fixed" {
			return rgba{}, false
		}
	}
	out := rgba{255, 255, 255, 1}
	for i := len(layers) - 1; i >= 0; i-- {
		out = layers[i].over(out)
	}
	return out, true
}
