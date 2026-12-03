package audit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"nvda-web/internal/ax"
	"nvda-web/internal/engine"
	"nvda-web/internal/ia2"
)

// Stop is one place the keyboard focus landed.
type Stop struct {
	Number int      `json:"number"`
	Ref    string   `json:"ref"`
	Role   string   `json:"role"`
	Name   string   `json:"name"`
	Path   string   `json:"path"`
	Speech []string `json:"speech"`
	id     ax.ID
	clip   ax.Rect
	image  []byte
}

func speech(s *engine.Session) []string {
	var out []string
	for _, u := range s.Drain("audit") {
		out = append(out, u.Text)
	}
	return out
}

func press(ctx context.Context, s *engine.Session, key string) ([]string, error) {
	err := s.Reader.SendKey(ctx, key)
	return speech(s), err
}

// Keyboard walks the page with the Tab key and reports what a keyboard user would run
// into. It only sends key presses: nothing is clicked or focused by script.
func Keyboard(ctx context.Context, s *engine.Session, limit int) ([]Stop, []Finding, error) {
	if limit <= 0 {
		limit = 200
	}
	w := &walk{s: s, visited: map[ax.ID]int{}, start: s.Reader.Tree().Source}
	s.Reader.Take()
	err := w.run(ctx, limit)
	if err == nil {
		w.visible(ctx)
	}
	for i := range w.out {
		if w.out[i].Steps == nil {
			w.out[i].Steps = []string{"Open " + w.start.URL, "Press Tab repeatedly"}
		}
	}
	return w.stops, w.out, err
}

type walk struct {
	s       *engine.Session
	start   *ax.Tree
	stops   []Stop
	visited map[ax.ID]int
	out     []Finding
}

func (w *walk) steps(n int, then ...string) []string {
	return append([]string{"Open " + w.start.URL, fmt.Sprintf("Press Tab %d times", n)}, then...)
}

func (w *walk) run(ctx context.Context, limit int) error {
	stuck := 0
	for n := 1; n <= limit; n++ {
		said, err := press(ctx, w.s, "tab")
		if err != nil {
			return err
		}
		t := w.s.Reader.Tree()
		if t.Source.Document != w.start.Document {
			f := Finding{Rule: "change-on-focus", Title: "Moving focus navigates to another page", Status: Confirmed, Severity: Serious,
				WCAG: []string{"3.2.1"}, Expected: "Focus alone does not change context", Observed: "The page changed to " + t.Source.URL, Steps: w.steps(n)}
			w.out = append(w.out, f)
			return nil
		}
		f := w.s.Reader.Focus()
		if f == nil || f == t.Root {
			w.unreached(n, false)
			return nil
		}
		if len(w.stops) > 0 && w.stops[len(w.stops)-1].id == f.ID {
			// Date and time fields and media players have several inner tab stops.
			if stuck++; stuck < 8 {
				continue
			}
			return w.trap(ctx, f, n)
		}
		stuck = 0
		if _, again := w.visited[f.ID]; again {
			w.loop(f, n)
			return nil
		}
		w.visited[f.ID] = len(w.stops)
		w.stops = append(w.stops, w.stop(ctx, f, said))
	}
	w.out = append(w.out, Finding{Rule: "keyboard-limit", Title: "Keyboard walk stopped early", Status: Unsupported, Severity: Minor,
		Expected: "Every tab stop is visited", Observed: fmt.Sprintf("Gave up after %d key presses", limit)})
	return nil
}

func (w *walk) stop(ctx context.Context, f *ia2.Accessible, said []string) Stop {
	d := f.Node.DOM
	st := Stop{Number: len(w.stops) + 1, Ref: Ref(f.ID), Role: f.Role.String(), Name: f.Name, Speech: said, id: f.ID}
	if d == nil {
		return st
	}
	st.Path = d.Path()
	b := d.Bounds
	page := w.s.Reader.Tree().Source.Content
	if b.Empty() || b.X+b.W <= 0 || b.Y+b.H <= 0 || b.X >= max(page.W, 1) {
		w.out = append(w.out, Finding{Rule: "focus-offscreen", Title: "Focus moves to something that cannot be seen", Status: Confirmed, Severity: Serious,
			WCAG: []string{"2.4.7"}, Element: elementOf(d, f), Expected: "The focused element is visible",
			Observed: fmt.Sprintf("Its box is %.0f by %.0f at (%.0f, %.0f)", b.W, b.H, b.X, b.Y), Steps: w.steps(st.Number)})
		return st
	}
	const margin = 6
	st.clip = ax.Rect{X: max(0, b.X-margin), Y: max(0, b.Y-margin), W: min(b.W+2*margin, 1600), H: min(b.H+2*margin, 1200)}
	st.image, _ = w.s.Page.Screenshot(ctx, &st.clip) // no picture means no verdict on visibility
	return st
}

// visible compares how each stop looked with focus with how it looks now. Identical
// pixels mean there is no focus indicator. Pages that change for other reasons can hide
// a missing indicator, but cannot cause a false report.
func (w *walk) visible(ctx context.Context) {
	t := w.s.Reader.Tree()
	if t.Source.Document != w.start.Document {
		return
	}
	// The walk is over; clearing the focus only keeps the last element's indicator out of
	// the comparison.
	if err := w.s.Page.Blur(ctx); err != nil {
		return
	}
	for _, st := range w.stops {
		a := t.ByID[st.id]
		if st.image == nil || a == nil || a.Node.DOM == nil || a.Is2(ia2.State2Editable) {
			continue // gone, or marked by its caret
		}
		after, err := w.s.Page.Screenshot(ctx, &st.clip)
		if err == nil && bytes.Equal(st.image, after) {
			w.out = append(w.out, Finding{Rule: "focus-visible", Title: "No visible focus indicator", Status: Confirmed, Severity: Serious,
				WCAG: []string{"2.4.7"}, Element: elementOf(a.Node.DOM, a), Expected: "The element looks different while it has focus",
				Observed: "Screenshots with and without focus are identical", Steps: w.steps(st.Number, "Compare the element with how it looks without focus")})
		}
	}
}

// trap is called when Tab no longer moves the focus.
func (w *walk) trap(ctx context.Context, f *ia2.Accessible, n int) error {
	for _, key := range []string{"shift+tab", "escape"} {
		if _, err := press(ctx, w.s, key); err != nil {
			return err
		}
		if now := w.s.Reader.Focus(); now == nil || now.ID != f.ID {
			w.out = append(w.out, Finding{Rule: "keyboard-trap", Title: "Tab does not leave this element", Status: Suspected, Severity: Serious,
				WCAG: []string{"2.1.2"}, Element: elementOf(f.Node.DOM, f), Expected: "Tab moves on, or the page explains how to leave",
				Observed: "Only " + key + " moves the focus away", Steps: w.steps(n)})
			return nil
		}
	}
	w.out = append(w.out, Finding{Rule: "keyboard-trap", Title: "Keyboard trap", Status: Confirmed, Severity: Critical,
		WCAG: []string{"2.1.2"}, Element: elementOf(f.Node.DOM, f), Expected: "Focus can be moved away with the keyboard",
		Observed: "Tab, Shift+Tab and Escape all leave the focus where it is", Steps: w.steps(n, "Press Shift+Tab", "Press Escape")})
	return nil
}

// loop is called when the focus returns to a place it has been before.
func (w *walk) loop(f *ia2.Accessible, n int) {
	for p := f; p != nil; p = p.Parent {
		if p.Role == ia2.RoleSystemDialog {
			return // dialogs are expected to keep the focus; use Dialog to test them
		}
	}
	w.unreached(n, true)
}

// unreached compares the tab stops with the controls that ought to be tab stops.
//
// Going round to the first control is how a page normally ends. It is a trap when there
// are controls further down that Tab never got to.
func (w *walk) unreached(n int, looped bool) {
	var missing []*ia2.Accessible
	var last ax.ID
	if len(w.stops) > 0 {
		last = w.stops[len(w.stops)-1].id
	}
	passed, beyond := false, false
	var find func(a *ia2.Accessible)
	find = func(a *ia2.Accessible) {
		passed = passed || a.ID == last
		if _, ok := w.visited[a.ID]; !ok && tabbable(a) {
			missing = append(missing, a)
			beyond = beyond || passed
		}
		for _, c := range a.Children {
			find(c)
		}
	}
	find(w.s.Reader.Tree().Root)
	looped = looped && beyond
	if len(missing) == 0 {
		return
	}
	if looped {
		a := missing[0]
		w.out = append(w.out, Finding{Rule: "keyboard-trap", Title: "Focus loops inside part of the page", Status: Confirmed, Severity: Critical,
			WCAG: []string{"2.1.2"}, Element: elementOf(w.stops[len(w.stops)-1].element(w)), Expected: "Tab reaches every control",
			Observed: fmt.Sprintf("Tab cycles through %d elements and never reaches %d others, such as %q", len(w.stops), len(missing), a.Name), Steps: w.steps(n)})
		return
	}
	for _, a := range missing[:min(len(missing), 20)] {
		w.out = append(w.out, Finding{Rule: "not-in-tab-order", Title: "Control is skipped by the Tab key", Status: Suspected, Severity: Serious,
			WCAG: []string{"2.1.1"}, Element: elementOf(a.Node.DOM, a), Expected: "Tab reaches the control",
			Observed: fmt.Sprintf("%d tab stops were visited, without this one", len(w.stops)), Steps: w.steps(n)})
	}
}

func (st Stop) element(w *walk) (*ax.Element, *ia2.Accessible) {
	a := w.s.Reader.Tree().ByID[st.id]
	if a == nil {
		return nil, nil
	}
	return a.Node.DOM, a
}

// tabbable reports whether Tab should stop at an element. Parts of composite widgets
// are reached with arrow keys and do not count.
func tabbable(a *ia2.Accessible) bool {
	d := a.Node.DOM
	if d == nil || !a.Is(ia2.StateFocusable) || a.Is(ia2.StateUnavailable) || d.Bounds.Empty() || d.Style("visibility") == "hidden" ||
		strings.HasPrefix(d.Attr("tabindex"), "-") || d.HasAttr("inert") {
		return false
	}
	switch a.Role {
	case ia2.RoleSystemDocument, ia2.RoleSystemRadiobutton, ia2.RoleSystemListitem, ia2.RoleSystemOutlineitem, ia2.RoleSystemPagetab,
		ia2.RoleSystemMenuitem, ia2.RoleIA2CheckMenuItem, ia2.RoleIA2RadioMenuItem, ia2.RoleSystemCell, ia2.RoleSystemRow,
		ia2.RoleSystemColumnheader, ia2.RoleSystemRowheader:
		return false
	}
	for p := d; p != nil; p = p.Parent {
		if p.ShadowRoot == "user-agent" {
			return false
		}
	}
	switch d.Tag {
	case "a", "area":
		return d.HasAttr("href") || d.HasAttr("tabindex")
	case "button", "select", "textarea", "input":
		return true
	}
	return d.HasAttr("tabindex") || d.HasAttr("contenteditable")
}

// ErrUnreachable is returned when Tab never reaches the element under test.
var ErrUnreachable = errors.New("the element cannot be reached with the Tab key")

// tabTo moves the focus to an element using only the Tab key.
func tabTo(ctx context.Context, s *engine.Session, id ax.ID) (int, error) {
	seen := map[ax.ID]bool{}
	for n := 0; n < 300; n++ {
		f := s.Reader.Focus()
		if f != nil && f.ID == id {
			return n, nil
		}
		if f != nil && n > 0 {
			if f.ID != s.Reader.Tree().Root.ID && seen[f.ID] {
				return n, ErrUnreachable
			}
			seen[f.ID] = true
		}
		if _, err := press(ctx, s, "tab"); err != nil {
			return n, err
		}
	}
	return 300, ErrUnreachable
}

func dialogs(t *ia2.Tree) []*ia2.Accessible {
	var out []*ia2.Accessible
	for _, a := range t.ByID {
		if a.Role == ia2.RoleSystemDialog {
			out = append(out, a)
		}
	}
	return out
}

func unreachable(url string, d *ax.Element, a *ia2.Accessible) Finding {
	return Finding{Rule: "not-in-tab-order", Title: "Control cannot be reached with the Tab key", Status: Confirmed, Severity: Critical,
		WCAG: []string{"2.1.1"}, Element: elementOf(d, a), Expected: "Tab reaches the control", Observed: "Tab went round the page without stopping here",
		Steps: []string{"Open " + url, "Press Tab until the focus returns to the start"}}
}

// Dialog opens a dialog with the keyboard and checks that focus moves into it, stays in
// it, and returns when it closes.
func Dialog(ctx context.Context, s *engine.Session, opener ax.ID) ([]string, []Finding, error) {
	t := s.Reader.Tree()
	a := t.ByID[opener]
	if a == nil {
		return nil, nil, fmt.Errorf("%s is not in the accessibility tree", Ref(opener))
	}
	before := dialogs(t)
	n, err := tabTo(ctx, s, opener)
	if errors.Is(err, ErrUnreachable) {
		return nil, []Finding{unreachable(t.Source.URL, a.Node.DOM, a)}, nil
	} else if err != nil {
		return nil, nil, err
	}
	steps := []string{"Open " + t.Source.URL, fmt.Sprintf("Press Tab until %q has focus (%d times)", a.Name, n), "Press Enter"}
	log, err := press(ctx, s, "enter")
	if err != nil {
		return log, nil, err
	}
	if err := s.Reader.Wait(ctx, 500*time.Millisecond); err != nil {
		return log, nil, err
	}
	log = append(log, speech(s)...)
	var dlg *ia2.Accessible
	for _, d := range dialogs(s.Reader.Tree()) {
		if !slices.ContainsFunc(before, func(o *ia2.Accessible) bool { return o.ID == d.ID }) {
			dlg = d
		}
	}
	var out []Finding
	add := func(f Finding) {
		f.Steps = append(slices.Clone(steps), f.Steps...)
		out = append(out, f)
	}
	if dlg == nil {
		add(Finding{Rule: "dialog-role", Title: "No dialog was exposed", Status: Suspected, Severity: Serious, WCAG: []string{"4.1.2"},
			Element: elementOf(a.Node.DOM, a), Expected: "role=dialog or <dialog>", Observed: "Pressing Enter did not add a dialog to the accessibility tree"})
		return log, out, nil
	}
	evidence := elementOf(dlg.Node.DOM, dlg)
	inside := func() bool {
		f := s.Reader.Focus()
		d := s.Reader.Tree().ByID[dlg.ID]
		return d != nil && d.Contains(f)
	}
	if strings.TrimSpace(dlg.Name) == "" {
		add(Finding{Rule: "container-name", Title: "Dialog has no accessible name", Status: Confirmed, Severity: Moderate, WCAG: []string{"4.1.2"},
			Element: evidence, Expected: "A name, usually from the dialog's heading", Observed: `Announced only as "dialog"`})
	}
	if !inside() {
		add(Finding{Rule: "dialog-focus", Title: "Focus does not move into the dialog", Status: Confirmed, Severity: Serious, WCAG: []string{"2.4.3"},
			Element: evidence, Expected: "Focus moves into the dialog when it opens", Observed: "Focus stayed behind it, so NVDA does not announce the dialog"})
	}
	seen := map[ax.ID]bool{}
	for range 60 {
		said, err := press(ctx, s, "tab")
		if err != nil {
			return log, out, err
		}
		log = append(log, said...)
		f := s.Reader.Focus()
		if f == nil || seen[f.ID] || s.Reader.Tree().ByID[dlg.ID] == nil {
			break
		}
		seen[f.ID] = true
		if !inside() && f != s.Reader.Tree().Root && dlg.Is2(ia2.State2Modal) {
			add(Finding{Rule: "dialog-contain", Title: "Focus leaves the open modal dialog", Status: Confirmed, Severity: Serious, WCAG: []string{"2.4.3"},
				Element: elementOf(f.Node.DOM, f), Expected: "Tab stays within a modal dialog", Observed: fmt.Sprintf("Tab moved to %q behind it", f.Name), Steps: []string{"Press Tab repeatedly"}})
			break
		}
	}
	said, err := press(ctx, s, "escape")
	log = append(log, said...)
	if err != nil {
		return log, out, err
	}
	// In browse mode NVDA keeps Escape for itself only in focus mode; the page always gets this one.
	if now := s.Reader.Tree().ByID[dlg.ID]; now != nil {
		add(Finding{Rule: "dialog-escape", Title: "Escape does not close the dialog", Status: Suspected, Severity: Moderate,
			Element: evidence, Expected: "Escape closes the dialog (ARIA Authoring Practices)", Observed: "The dialog is still open", Steps: []string{"Press Escape"}})
	} else if f := s.Reader.Focus(); f == nil || f.ID != opener {
		where := "the top of the page"
		if f != nil && f != s.Reader.Tree().Root {
			where = fmt.Sprintf("%q", f.Name)
		}
		add(Finding{Rule: "dialog-return", Title: "Focus is lost when the dialog closes", Status: Confirmed, Severity: Moderate, WCAG: []string{"2.4.3"},
			Element: elementOf(a.Node.DOM, a), Expected: "Focus returns to the control that opened the dialog", Observed: "Focus went to " + where, Steps: []string{"Press Escape"}})
	}
	return log, out, nil
}

// Activate operates a control with the keyboard and checks that the result is
// announced: status messages, validation errors, new content.
func Activate(ctx context.Context, s *engine.Session, id ax.ID, key string, wait time.Duration) ([]string, []Finding, error) {
	t := s.Reader.Tree()
	a := t.ByID[id]
	if a == nil {
		return nil, nil, fmt.Errorf("%s is not in the accessibility tree", Ref(id))
	}
	n, err := tabTo(ctx, s, id)
	if errors.Is(err, ErrUnreachable) {
		return nil, []Finding{unreachable(t.Source.URL, a.Node.DOM, a)}, nil
	} else if err != nil {
		return nil, nil, err
	}
	before := s.Reader.Tree()
	log, err := press(ctx, s, key)
	if err != nil {
		return log, nil, err
	}
	if err := s.Reader.Wait(ctx, wait); err != nil {
		return log, nil, err
	}
	log = append(log, speech(s)...)
	after := s.Reader.Tree()
	if after.Source.Document != before.Source.Document {
		return log, nil, nil
	}
	heard := squash(strings.Join(log, " "))
	var silent []string
	var first *ia2.Accessible
	for _, e := range textOf(after) {
		was := before.Source.Elements[e.ID]
		txt := squash(e.Text)
		if txt == "" || was != nil && was.Rendered && squash(was.Text) == txt || strings.Contains(heard, txt) {
			continue
		}
		silent = append(silent, txt)
		if first == nil {
			first = after.Get(e.ID)
		}
	}
	if len(silent) == 0 {
		return log, nil, nil
	}
	return log, []Finding{{Rule: "silent-change", Title: "New content is not announced", Status: Suspected, Severity: Serious, WCAG: []string{"4.1.3"},
		Element: elementOf(first.Node.DOM, first), Expected: "Status messages and errors are announced without moving focus",
		Observed: fmt.Sprintf("%q appeared, and NVDA did not say it", truncate(strings.Join(silent, " / "), 160)),
		Steps:    []string{"Open " + t.Source.URL, fmt.Sprintf("Press Tab until %q has focus (%d times)", a.Name, n), "Press " + key}}}, nil
}

func textOf(t *ia2.Tree) []*ax.Element {
	var out []*ax.Element
	var walk func(e *ax.Element)
	walk = func(e *ax.Element) {
		if e.Tag == "#text" && e.Rendered && !e.Bounds.Empty() {
			out = append(out, e)
		}
		for _, c := range e.Children {
			walk(c)
		}
	}
	if t.Source.DOM != nil {
		walk(t.Source.DOM)
	}
	return out
}

func squash(s string) string { return strings.Join(strings.Fields(s), " ") }

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
