package browsemode

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"nvda-web/internal/ax"
	"nvda-web/internal/ia2"
	"nvda-web/internal/nvda/config"
	ct "nvda-web/internal/nvda/controltypes"
	"nvda-web/internal/nvda/speech"
	"nvda-web/internal/nvda/textinfo"
	"nvda-web/internal/nvda/vbuf"
)

// Press handles a key the way NVDA does: as a screen reader command where one
// applies, otherwise by passing it to the page. Gestures use NVDA's syntax, such as
// "h", "shift+tab", "control+alt+downArrow" or "NVDA+space".
func (r *Reader) Press(ctx context.Context, gesture string) error {
	g := canonical(gesture)
	if strings.HasPrefix(g, "nvda+") {
		return r.command(ctx, g)
	}
	d := r.cur
	if r.FocusMode() {
		if g == "escape" && !d.disableAuto && !d.application {
			if f := r.Focus(); f != nil {
				switch r.object(f).Role {
				case ct.RoleMenuitem, ct.RoleRadiomenuitem, ct.RoleCheckmenuitem, ct.RoleTablecell:
					return r.send(ctx, gesture) // menus get the escape key themselves
				}
			}
			d.passThrough = false
			r.reportMode()
			return nil
		}
		return r.sendInFocusMode(ctx, gesture, g)
	}
	if move, ok := caretMoves[g]; ok {
		r.move(ctx, move)
		return nil
	}
	if t, ok := tableMoves[g]; ok {
		r.tableMove(ctx, t)
		return nil
	}
	switch g {
	case "enter", "space":
		return r.activate(ctx)
	case "tab", "shift+tab":
		return r.tab(ctx, gesture, g == "tab")
	}
	key, back := strings.CutPrefix(g, "shift+")
	if q, ok := quickKeys[key]; ok {
		r.QuickNav(ctx, q, !back)
		return nil
	}
	if len([]rune(key)) == 1 {
		// NVDA traps unassigned characters in browse mode instead of typing them.
		r.message("no browse mode command: " + gesture)
		return nil
	}
	return r.send(ctx, gesture)
}

// canonical lower-cases a gesture and orders its modifiers.
func canonical(g string) string {
	g = strings.ToLower(strings.TrimSpace(g))
	g = strings.ReplaceAll(g, "ctrl+", "control+")
	parts := strings.Split(g, "+")
	if len(parts) < 2 || strings.HasSuffix(g, "+") {
		return g
	}
	main := parts[len(parts)-1]
	out := ""
	for _, m := range []string{"nvda", "control", "alt", "shift"} {
		for _, p := range parts[:len(parts)-1] {
			if p == m {
				out += m + "+"
			}
		}
	}
	return out + main
}

// send passes a key to the page and announces the result.
func (r *Reader) send(ctx context.Context, gesture string) error {
	if err := r.host.PressKey(ctx, gesture); err != nil {
		return err
	}
	return r.settle(ctx)
}

// --- caret movement ------------------------------------------------------------

type move struct {
	unit speech.Unit
	dir  int // -1, 0 (edge of the line or document) or 1
	edge string
}

var caretMoves = map[string]move{
	"downarrow": {speech.UnitLine, 1, ""}, "uparrow": {speech.UnitLine, -1, ""},
	"rightarrow": {speech.UnitCharacter, 1, ""}, "leftarrow": {speech.UnitCharacter, -1, ""},
	"control+rightarrow": {speech.UnitWord, 1, ""}, "control+leftarrow": {speech.UnitWord, -1, ""},
	"control+downarrow": {speech.UnitParagraph, 1, ""}, "control+uparrow": {speech.UnitParagraph, -1, ""},
	"home": {speech.UnitCharacter, 0, "lineStart"}, "end": {speech.UnitCharacter, 0, "lineEnd"},
	"control+home": {speech.UnitLine, 0, "top"}, "control+end": {speech.UnitLine, 0, "bottom"},
	"pagedown": {speech.UnitLine, 25, ""}, "pageup": {speech.UnitLine, -25, ""},
}

func (d *document) line(cfg *config.Config, at int) (int, int) {
	n, screen := cfg.LineLimits()
	return d.buf.Line(at, n, screen)
}

func (r *Reader) unit(u speech.Unit, at int) (int, int) {
	b := r.cur.buf
	switch u {
	case speech.UnitCharacter:
		return at, min(at+1, b.Len())
	case speech.UnitWord:
		// Words do not cross fields.
		s, e := b.Line(at, 0, false)
		ws, we := word([]rune(b.Slice(s, e)), at-s)
		return s + ws, s + we
	case speech.UnitParagraph:
		return b.Line(at, 0, true)
	}
	return r.cur.line(r.Config, at)
}

// word finds the word at a position, with the space that follows it. Punctuation
// stands alone, as in the Unicode segmentation NVDA uses.
func word(t []rune, at int) (int, int) {
	isWord := func(c rune) bool {
		return unicode.IsLetter(c) || unicode.IsDigit(c) || unicode.IsMark(c) || c == '_' || c == '\'' || c == '’'
	}
	for i := 0; i < len(t); {
		j := i + 1
		if isWord(t[i]) {
			for j < len(t) && isWord(t[j]) {
				j++
			}
		}
		for j < len(t) && unicode.IsSpace(t[j]) {
			j++
		}
		if at < j {
			return i, j
		}
		i = j
	}
	return at, len(t)
}

func (r *Reader) move(ctx context.Context, m move) {
	d := r.cur
	n := d.buf.Len()
	if n == 0 {
		r.message("blank")
		return
	}
	at := d.caret
	switch m.edge {
	case "lineStart":
		at, _ = d.line(r.Config, at)
	case "lineEnd":
		_, e := d.line(r.Config, at)
		at = e - 1
	case "top":
		at = 0
	case "bottom":
		at = n - 1
		at, _ = r.unit(m.unit, at)
	}
	for i := 0; i < m.dir; i++ {
		if _, e := r.unit(m.unit, at); e < n {
			at = e
		}
	}
	for i := 0; i > m.dir; i-- {
		if s, _ := r.unit(m.unit, at); s > 0 {
			at, _ = r.unit(m.unit, s-1)
		}
	}
	s, e := r.unit(m.unit, at)
	r.speak(s, e, speech.TextOptions{Unit: m.unit, Reason: ct.ReasonCaret})
	r.setCaret(ctx, at)
}

func (r *Reader) setCaret(ctx context.Context, at int) {
	d := r.cur
	d.caret, d.lastMoveWasFocus, d.table = at, false, nil
	if n := d.buf.ControlAt(at); n != nil && n.Field.ID != d.root {
		// Best effort: scrolling only matters for lazily loaded content.
		_ = r.host.ScrollIntoView(ctx, n.Field.ID)
	}
}

// SetCaret moves the virtual cursor to an object and reads it.
func (r *Reader) SetCaret(ctx context.Context, id ax.ID) error {
	n := r.cur.buf.ByID[id]
	if n == nil {
		if a := r.tree.Get(id); a != nil {
			n = r.cur.nodeFor(a)
		}
	}
	if n == nil {
		return fmt.Errorf("e%d is not in the current browse mode document", id)
	}
	s, e := n.Range()
	r.speak(s, e, speech.TextOptions{Reason: ct.ReasonQuickNav})
	r.setCaret(ctx, s)
	return nil
}

// --- activation ------------------------------------------------------------------

// focusable returns the object at the caret that can take focus.
func (r *Reader) focusable() *ia2.Accessible {
	for n := r.cur.buf.ControlAt(r.cur.caret); n != nil; n = n.Parent() {
		if n.Field.ID == r.cur.root {
			return nil
		}
		if a := n.Accessible(); a.Is(ia2.StateFocusable) {
			return a
		}
	}
	return nil
}

func (r *Reader) assist(format string, args ...any) {
	r.Assisted = append(r.Assisted, fmt.Sprintf(format, args...))
}

func (r *Reader) takeFocus(ctx context.Context, a *ia2.Accessible) error {
	r.assist("focused e%d (%s %q)", a.ID, a.Role, a.Name)
	return r.host.SetFocus(ctx, a.ID)
}

// activate ports script_activatePosition: enter or space in browse mode.
func (r *Reader) activate(ctx context.Context) error {
	d := r.cur
	if f := r.focusable(); f != nil && f.ID != r.focus && f.Role != ia2.RoleSystemDialog && f.Role != ia2.RoleSystemApplication {
		d.pendingFocus, d.pendingSpoken = f.ID, r.object(f).Cache()
		if err := r.takeFocus(ctx, f); err != nil {
			return err
		}
	}
	n := d.buf.ControlAt(d.caret)
	if n == nil {
		return nil
	}
	a := n.Accessible()
	// The innermost object is often plain text; act on the control around it.
	for a.Parent != nil && a.ID != d.root && !a.Is(ia2.StateFocusable) && len(a.Actions) == 0 {
		a = a.Parent
	}
	switch {
	case a.ID == d.root:
		return nil
	case r.shouldPassThrough(a, ct.ReasonNone):
		if a.ID != r.focus {
			if err := r.host.SetFocus(ctx, a.ID); err != nil {
				return err
			}
		}
		d.passThrough = true
		r.reportMode()
	case a.Role == ia2.RoleIA2EmbeddedObject || a.Role == ia2.RoleSystemApplication || a.Role == ia2.RoleSystemDialog:
		if err := r.takeFocus(ctx, a); err != nil {
			return err
		}
	default:
		r.assist("activated e%d (%s %q)", a.ID, a.Role, a.Name)
		if err := r.host.DoAction(ctx, a.ID); err != nil {
			return err
		}
	}
	return r.settle(ctx)
}

// tab ports _tabOverride: tab continues from the virtual cursor when it has left the focus.
func (r *Reader) tab(ctx context.Context, gesture string, next bool) error {
	d := r.cur
	f := r.Focus()
	if d.lastMoveWasFocus || f == nil {
		return r.send(ctx, gesture)
	}
	fn := d.buf.ByID[f.ID]
	if fn != nil && f.Role != ia2.RoleSystemDocument {
		if s, e := fn.Range(); d.caret >= s && d.caret < e {
			return r.send(ctx, gesture)
		}
	}
	n := d.buf.Find(d.caret, next, func(n *vbuf.Node) bool { return n.Accessible().Is(ia2.StateFocusable) && n.Field.ID != d.root })
	if n == nil {
		return r.send(ctx, gesture)
	}
	if n.Field.ID == r.focus {
		s, e := n.Range()
		d.caret, d.lastMoveWasFocus = s, true
		r.speak(s, e, speech.TextOptions{Reason: ct.ReasonFocus})
		return nil
	}
	if err := r.takeFocus(ctx, n.Accessible()); err != nil {
		return err
	}
	return r.settle(ctx)
}

// --- NVDA commands -----------------------------------------------------------------

func (r *Reader) command(ctx context.Context, g string) error {
	d := r.cur
	if t, ok := tableReads[g]; ok {
		r.tableRead(ctx, t)
		return nil
	}
	switch g {
	case "nvda+space":
		r.ToggleMode(ctx)
		return r.settle(ctx)
	case "nvda+uparrow":
		if r.FocusMode() {
			if f := r.Focus(); f != nil {
				r.say("speech", r.fieldText(ctx, f, r.object(f)))
			}
			return nil
		}
		s, e := d.line(r.Config, d.caret)
		r.speak(s, e, speech.TextOptions{Unit: speech.UnitLine, Reason: ct.ReasonCaret})
	case "nvda+downarrow":
		r.SayAll(ctx)
	case "nvda+tab":
		if f := r.Focus(); f != nil {
			r.say("speech", r.speaker.Object(r.object(f), ct.ReasonQuery))
		}
	case "nvda+t":
		r.message(r.tree.Source.Title)
	case "nvda+k":
		r.linkDestination()
	case "nvda+d":
		r.details(ctx)
	default:
		return fmt.Errorf("unsupported NVDA command %q", g)
	}
	return nil
}

// ToggleMode switches manually between browse and focus mode (NVDA+space).
func (r *Reader) ToggleMode(ctx context.Context) {
	d := r.cur
	if d.application {
		return
	}
	d.passThrough = !d.passThrough
	d.disableAuto = d.passThrough
	if d.passThrough {
		if f := r.focusable(); f != nil && f.ID != r.focus {
			d.pendingFocus, d.pendingSpoken = f.ID, r.object(f).Cache()
			_ = r.takeFocus(ctx, f)
		}
	}
	r.reportMode()
}

// SayAll reads from the virtual cursor to the end of the document.
func (r *Reader) SayAll(ctx context.Context) {
	d := r.cur
	for at := d.caret; at < d.buf.Len(); {
		s, e := d.line(r.Config, at)
		r.speak(max(s, at), e, speech.TextOptions{Unit: speech.UnitLine, Reason: ct.ReasonSayAll})
		r.cur.caret = s
		at = max(e, at+1)
	}
	d.lastMoveWasFocus = false
}

func (r *Reader) linkDestination() {
	for n := r.cur.buf.ControlAt(r.cur.caret); n != nil; n = n.Parent() {
		if a := n.Accessible(); a.Role == ia2.RoleSystemLink {
			r.message(a.Value)
			return
		}
	}
	r.message("Not a link.")
}

// details reads what aria-details of the object at the caret or focus points to.
func (r *Reader) details(ctx context.Context) {
	a := r.Focus()
	if !r.FocusMode() {
		if n := r.cur.buf.ControlAt(r.cur.caret); n != nil {
			a = n.Accessible()
		}
	} else if a != nil && a.Is2(ia2.State2Editable) {
		if c, err := r.host.Caret(ctx, a.ID); err == nil && !c.Field {
			buf, at, _ := r.richText(a, c)
			for r.wordEnd(buf, at) {
				at++
			}
			if n := buf.ControlAt(at); n != nil && n.Field.ID != a.ID {
				a = r.tree.ByID[n.Field.ID]
			}
		}
	}
	if a == nil || len(a.Details) == 0 {
		r.message("No additional details")
		return
	}
	for _, t := range a.Details {
		r.message(strings.Join(strings.Fields(textinfo.TextFrom(t)), " "))
	}
}

// --- focus mode text ---------------------------------------------------------------

var editMoves = map[string]speech.Unit{
	"uparrow": speech.UnitLine, "downarrow": speech.UnitLine, "pageup": speech.UnitLine, "pagedown": speech.UnitLine,
	"control+home": speech.UnitLine, "control+end": speech.UnitLine,
	"leftarrow": speech.UnitCharacter, "rightarrow": speech.UnitCharacter, "home": speech.UnitCharacter, "end": speech.UnitCharacter,
	"control+leftarrow": speech.UnitWord, "control+rightarrow": speech.UnitWord,
}

func (r *Reader) sendInFocusMode(ctx context.Context, gesture, g string) error {
	unit, moves := editMoves[g]
	before := r.focus
	was := r.Focus()
	if err := r.send(ctx, gesture); err != nil {
		return err
	}
	f := r.Focus()
	if !moves || f == nil || was == nil || f.ID != before || !r.object(f).HasNavigableText() || f.ID == r.cur.root {
		return nil
	}
	// Windows moves to the start of the next word, other platforms to the end of this
	// one. Read the next word either way, as a Windows user would hear it.
	r.skipSpace = g == "control+rightarrow"
	defer func() { r.skipSpace = false }()
	return r.speakCaret(ctx, f, unit)
}

// speakCaret reads the unit at the caret after it moved.
func (r *Reader) speakCaret(ctx context.Context, f *ia2.Accessible, unit speech.Unit) error {
	c, err := r.host.Caret(ctx, f.ID)
	if err != nil {
		return err
	}
	if c.Field {
		t := []rune(c.Text)
		at := min(c.Start, len(t))
		for r.skipSpace && at < len(t) && unicode.IsSpace(t[at]) {
			at++
		}
		s, e := plainUnit(t, at, unit)
		text := strings.TrimRight(string(t[s:e]), "\r\n")
		switch {
		case text == "" || unit != speech.UnitCharacter && speech.IsBlank(text):
			text = "blank"
		case unit == speech.UnitCharacter:
			text = speech.CharacterName(text)
		}
		r.say("speech", []string{text})
		return nil
	}
	buf, at, lineEnd := r.richText(f, c)
	for r.skipSpace && r.wordEnd(buf, at) {
		at++
	}
	if at >= buf.Len() && unit != speech.UnitLine || lineEnd && unit == speech.UnitCharacter {
		r.say("speech", []string{"blank"})
		return nil
	}
	if lineEnd {
		at--
	}
	s, e := at, at+1
	switch unit {
	case speech.UnitLine:
		s, e = buf.Line(at, 0, true)
	case speech.UnitWord:
		ls, le := buf.Line(at, 0, false)
		s, e = word([]rune(buf.Slice(ls, le)), at-ls)
		s, e = s+ls, e+ls
	}
	for _, seq := range r.field.Text(withoutRoot(buf.Commands(s, e)), speech.TextOptions{Unit: unit, Reason: ct.ReasonCaret}) {
		r.say("speech", seq)
	}
	return nil
}

func plainUnit(t []rune, at int, unit speech.Unit) (int, int) {
	switch unit {
	case speech.UnitCharacter:
		return at, min(at+1, len(t))
	case speech.UnitWord:
		return word(t, at)
	}
	s, e := at, at
	for s > 0 && t[s-1] != '\n' {
		s--
	}
	for e < len(t) && t[e] != '\n' {
		e++
	}
	return s, e
}

// richText renders a contenteditable and locates the caret in it. CDP does not expose
// IAccessibleText caret offsets, so the DOM selection is mapped onto the rendering.
//
// lineEnd is set when the caret is after the last character of a line.
func (r *Reader) richText(f *ia2.Accessible, c *ax.Caret) (buf *vbuf.Buffer, at int, lineEnd bool) {
	buf = vbuf.RenderEditable(f, r.url())
	at = buf.Locate(c.Node, c.Offset)
	if at > 0 && c.Offset > 0 {
		_, e := buf.Line(at-1, 0, true)
		lineEnd = e == at
	}
	return buf, at, lineEnd
}

// wordEnd reports whether the caret is between a word and the space after it, where
// word movement stops on macOS and Linux but not on Windows.
func (r *Reader) wordEnd(b *vbuf.Buffer, at int) bool {
	return at < b.Len() && b.Slice(at, at+1) != "\n" && speech.IsBlank(b.Slice(at, at+1))
}

// withoutRoot drops the editable itself, which focus has already announced.
func withoutRoot(c []textinfo.Command) []textinfo.Command {
	if len(c) > 1 && c[0].Kind == textinfo.ControlStart {
		return c[1 : len(c)-1]
	}
	return c
}

// fieldText speaks the selection, or the line at the caret, of an editable object.
func (r *Reader) fieldText(ctx context.Context, f *ia2.Accessible, o speech.Object) []string {
	c, err := r.host.Caret(ctx, f.ID)
	if err != nil {
		return nil // the element went away; the next refresh reports it
	}
	if c.Selected != "" {
		return []string{"selected " + c.Selected}
	}
	var out []string
	if p := f.Attrs["placeholder"]; p != "" && (c.Field && c.Text == "" || !c.Field && strings.TrimSpace(f.Text) == "") {
		out = append(out, p)
	}
	if c.Field {
		t := []rune(c.Text)
		s, e := plainUnit(t, min(c.Start, len(t)), speech.UnitLine)
		if line := string(t[s:e]); speech.IsBlank(line) {
			return append(out, "blank")
		} else {
			return append(out, line)
		}
	}
	buf, at, lineEnd := r.richText(f, c)
	if lineEnd {
		at--
	}
	if buf.Len() == 0 || strings.TrimSpace(buf.Slice(0, buf.Len())) == "" {
		return append(out, "blank")
	}
	s, e := buf.Line(min(at, buf.Len()-1), 0, true)
	for _, seq := range r.field.Text(withoutRoot(buf.Commands(s, e)), speech.TextOptions{Unit: speech.UnitLine, Reason: ct.ReasonCaret}) {
		out = append(out, seq...)
	}
	return out
}

// SendKey passes a key straight to the page, whatever the mode, and announces the
// result. Keyboard audits use it: NVDA's own commands can move focus or click on the
// user's behalf, which would hide keyboard problems.
func (r *Reader) SendKey(ctx context.Context, gesture string) error { return r.send(ctx, gesture) }
