// Package browsemode ports NVDA's browse mode: the virtual cursor, quick navigation
// and the switching between browse and focus mode.
//
// Ported from NVDA source/browseMode.py, cursorManager.py, documentBase.py,
// virtualBuffers/ and nvdaHelper/remote/ia2LiveRegions.cpp.
package browsemode

import (
	"context"
	"strings"
	"time"

	"nvda-web/internal/ax"
	"nvda-web/internal/ia2"
	"nvda-web/internal/nvda/config"
	ct "nvda-web/internal/nvda/controltypes"
	"nvda-web/internal/nvda/speech"
	"nvda-web/internal/nvda/textinfo"
	"nvda-web/internal/nvda/vbuf"
)

// Host is the browser as the screen reader sees it.
type Host interface {
	Snapshot(ctx context.Context) (*ax.Tree, error)
	Settle(ctx context.Context) error
	PressKey(ctx context.Context, gesture string) error
	Caret(ctx context.Context, id ax.ID) (*ax.Caret, error)
	// SetFocus and DoAction are what NVDA does on the user's behalf. They bypass the
	// keyboard, so every use is recorded in Reader.Assisted.
	SetFocus(ctx context.Context, id ax.ID) error
	DoAction(ctx context.Context, id ax.ID) error
	ScrollIntoView(ctx context.Context, id ax.ID) error
}

// Utterance is one announcement.
type Utterance struct {
	// Kind is "speech", "live" (live region), "alert" or "mode" (NVDA status message).
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// Reader is a screen reader session on one page.
type Reader struct {
	host   Host
	Config *config.Config

	speaker *speech.Speaker
	// field speaks text inside the focused editable, which NVDA tracks separately.
	field      *speech.Speaker
	fieldOwner ax.ID
	skipSpace  bool

	tree *ia2.Tree
	docs map[ax.ID]*document
	cur  *document

	focus     ax.ID
	ancestors []ax.ID
	spoken    speech.Spoken
	lastMode  bool

	out []Utterance
	// Assisted lists the times NVDA moved focus or activated something without a
	// key press reaching the page.
	Assisted []string
}

// document is one browse mode document: the page, or a dialog on it.
type document struct {
	root ax.ID
	buf  *vbuf.Buffer
	// caret and anchor delimit the selection.
	caret int

	passThrough      bool
	disableAuto      bool
	hadFirstFocus    bool
	lastFocus        ax.ID
	pendingFocus     ax.ID
	pendingSpoken    speech.Spoken
	lastMoveWasFocus bool
	application      bool
	table            *tableSelection
}

// New creates a reader. Call Load before anything else.
func New(host Host, cfg *config.Config) *Reader {
	return &Reader{host: host, Config: cfg, speaker: &speech.Speaker{Config: cfg}, field: &speech.Speaker{Config: cfg}, docs: map[ax.ID]*document{}}
}

func (r *Reader) say(kind string, seq []string) {
	if t := speech.Join(seq); t != "" {
		r.out = append(r.out, Utterance{kind, t})
	}
}

func (r *Reader) message(text string) { r.out = append(r.out, Utterance{"mode", text}) }

// Take returns the announcements since the last call.
func (r *Reader) Take() []Utterance {
	o := r.out
	r.out = nil
	return o
}

// Tree is the current accessibility tree.
func (r *Reader) Tree() *ia2.Tree { return r.tree }

// Buffer is the current browse mode document.
func (r *Reader) Buffer() *vbuf.Buffer { return r.cur.buf }

// Caret is the virtual cursor's offset in the buffer.
func (r *Reader) Caret() int { return r.cur.caret }

// FocusMode reports whether keys go to the page.
func (r *Reader) FocusMode() bool { return r.cur.passThrough || r.cur.application }

// Focus is the focused object, or nil.
func (r *Reader) Focus() *ia2.Accessible { return r.tree.ByID[r.focus] }

func (r *Reader) url() string { return r.tree.Source.URL }

func (r *Reader) object(a *ia2.Accessible) speech.Object { return speech.NewObject(a, r.url()) }

// Load starts reading the page that is currently open.
func (r *Reader) Load(ctx context.Context) error {
	t, err := r.host.Snapshot(ctx)
	if err != nil {
		return err
	}
	r.load(ctx, t)
	return nil
}

func (r *Reader) load(ctx context.Context, t *ax.Tree) {
	r.tree = ia2.Build(t)
	r.speaker.Reset()
	r.field.Reset()
	r.docs = map[ax.ID]*document{}
	r.focus, r.ancestors, r.lastMode = 0, nil, false
	f := r.tree.Focus
	if f == nil {
		f = r.tree.Root
	}
	r.cur = r.document(r.documentRoot(f))
	r.gainFocus(ctx, f, nil)
}

// Refresh takes a new snapshot and announces what changed.
func (r *Reader) Refresh(ctx context.Context) error {
	t, err := r.host.Snapshot(ctx)
	if err != nil {
		return err
	}
	if t.Document != r.tree.Source.Document {
		r.load(ctx, t)
		return nil
	}
	old := r.tree
	r.tree = ia2.Build(t)
	for id, d := range r.docs {
		if root := r.tree.ByID[id]; root != nil {
			d.render(root, r.url())
		} else {
			delete(r.docs, id)
		}
	}
	focus := r.tree.Focus
	if focus == nil {
		focus = r.tree.Root
	}
	if r.docs[r.cur.root] == nil {
		r.cur = r.document(r.documentRoot(focus))
	}
	if focus.ID != r.focus {
		activated := r.cur.pendingFocus == focus.ID
		r.gainFocus(ctx, focus, old)
		if activated {
			r.ancestorChanges(focus, old)
		}
	} else {
		r.focusChanges(focus)
		r.ancestorChanges(focus, old)
	}
	r.liveRegions(old)
	return nil
}

// Wait keeps listening for a while, so that delayed announcements are heard.
func (r *Reader) Wait(ctx context.Context, d time.Duration) error {
	deadline := time.Now().Add(d)
	for {
		if err := r.Refresh(ctx); err != nil {
			return err
		}
		left := time.Until(deadline)
		if left <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(left, 100*time.Millisecond)):
		}
	}
}

// settle waits for the page to react to an action, then announces the result.
func (r *Reader) settle(ctx context.Context) error {
	if err := r.host.Settle(ctx); err != nil {
		return err
	}
	return r.Refresh(ctx)
}

// documentRoot finds the browse mode document an object belongs to. Web dialogs have
// their own; ARIA applications have none.
func (r *Reader) documentRoot(a *ia2.Accessible) (root *ia2.Accessible, application bool) {
	for p := a; p != nil && p.Parent != nil; p = p.Parent {
		switch p.Role {
		case ia2.RoleSystemApplication:
			application = true
		case ia2.RoleSystemDialog:
			if root == nil && !application {
				root = p
			}
		}
	}
	if root == nil {
		root = r.tree.Root
	}
	return root, application
}

func (r *Reader) document(root *ia2.Accessible, application bool) *document {
	d := r.docs[root.ID]
	if d == nil {
		d = &document{root: root.ID}
		d.render(root, r.url())
		r.docs[root.ID] = d
	}
	d.application = application
	return d
}

// render rebuilds the buffer and keeps the caret on the same content.
func (d *document) render(root *ia2.Accessible, url string) {
	old := d.buf
	d.buf = vbuf.Render(root, url)
	if old == nil || old.Len() == 0 {
		return
	}
	for n := old.ControlAt(d.caret); n != nil; n = n.Parent() {
		start, _ := n.Range()
		if now := d.buf.ByID[n.Field.ID]; now != nil {
			s, e := now.Range()
			d.caret = min(s+d.caret-start, max(s, e-1))
			break
		}
	}
	d.caret = max(0, min(d.caret, d.buf.Len()-1))
}

// --- focus -----------------------------------------------------------------

func path(a *ia2.Accessible) []ax.ID {
	var out []ax.ID
	for p := a.Parent; p != nil; p = p.Parent {
		out = append([]ax.ID{p.ID}, out...)
	}
	return out
}

// gainFocus handles the focus moving to another object.
func (r *Reader) gainFocus(ctx context.Context, a *ia2.Accessible, old *ia2.Tree) {
	prevPath := append(append([]ax.ID(nil), r.ancestors...), r.focus)
	newPath := path(a)
	level := 0
	for level < len(newPath) && level < len(prevPath) && newPath[level] == prevPath[level] {
		level++
	}
	r.focus, r.ancestors = a.ID, newPath
	r.field.Reset()
	r.fieldOwner = a.ID

	d := r.document(r.documentRoot(a))
	if d != r.cur || !d.hadFirstFocus {
		r.cur = d
		r.documentGainFocus(ctx, a, newPath, level)
		return
	}
	r.focusEvent(ctx, a, newPath, level)
}

// documentGainFocus ports BrowseModeDocumentTreeInterceptor.event_treeInterceptor_gainFocus.
func (r *Reader) documentGainFocus(ctx context.Context, a *ia2.Accessible, anc []ax.ID, level int) {
	d := r.cur
	first := !d.hadFirstFocus
	if first {
		r.focusEvent(ctx, a, anc, level)
		d.hadFirstFocus = true
	}
	if !d.passThrough && !d.application {
		rootIndex := len(anc)
		for i, id := range anc {
			if id == d.root {
				rootIndex = i
			}
		}
		if first || level <= rootIndex && a.ID != d.root {
			if root := r.tree.ByID[d.root]; root != nil {
				r.say("speech", r.speaker.Object(r.object(root), ct.ReasonFocus))
			}
		}
		s, e := d.line(r.Config, d.caret)
		r.speak(s, e, speech.TextOptions{Unit: speech.UnitLine, Reason: ct.ReasonCaret})
	}
	r.reportMode()
	if !first {
		r.focusEvent(ctx, a, anc, level)
	}
}

// enterAncestors announces newly entered containers (focusEntered events).
func (r *Reader) enterAncestors(anc []ax.ID, level int) {
	for _, id := range anc[min(level, len(anc)):] {
		a := r.tree.ByID[id]
		if a == nil {
			continue
		}
		if o := r.object(a); o.Presentable(r.Config) {
			r.say("speech", r.speaker.Object(o, ct.ReasonFocusEntered))
		}
	}
}

// speakFocus announces an object in focus mode, with its text when it is editable.
func (r *Reader) speakFocus(ctx context.Context, a *ia2.Accessible) {
	o := r.object(a)
	seq := r.speaker.Object(o, ct.ReasonFocus)
	if o.HasNavigableText() && a.ID != r.cur.root {
		seq = append(seq, r.fieldText(ctx, a, o)...)
	}
	r.say("speech", seq)
	r.spoken = o.Cache()
}

// focusEvent ports BrowseModeDocumentTreeInterceptor.event_gainFocus.
func (r *Reader) focusEvent(ctx context.Context, a *ia2.Accessible, anc []ax.ID, level int) {
	d := r.cur
	o := r.object(a)
	if d.application {
		r.enterAncestors(anc, level)
		r.speakFocus(ctx, a)
		return
	}
	if a.ID == d.root {
		if d.passThrough {
			r.enterAncestors(anc, level)
			r.speakFocus(ctx, a)
		}
		r.spoken = o.Cache()
		return
	}
	if !d.passThrough && o.Role == ct.RoleDocument && !o.States.Has(ct.StateEditable) {
		r.spoken = o.Cache()
		return
	}
	previousGone := d.lastFocus != 0 && r.tree.ByID[d.lastFocus] == nil
	d.lastFocus = a.ID
	node := d.nodeFor(a)
	if node == nil {
		// Not rendered, such as an option inside a list box.
		if !d.passThrough && r.shouldPassThrough(a, ct.ReasonFocus) {
			d.passThrough = true
			r.reportMode()
			r.enterAncestors(anc, level)
		}
		r.speakFocus(ctx, a)
		return
	}
	pending := d.pendingFocus
	d.pendingFocus = 0
	start, end := node.Range()
	if d.hadFirstFocus && !previousGone && pending == a.ID {
		// NVDA moved the focus itself, so only changes since then are news.
		if d.passThrough {
			r.enterAncestors(anc, level)
			r.speakFocus(ctx, a)
			return
		}
		r.say("speech", r.speaker.Changes(o, d.pendingSpoken))
		r.spoken = o.Cache()
		return
	}
	d.passThrough = r.shouldPassThrough(a, ct.ReasonFocus)
	if !d.passThrough {
		r.speak(start, end, speech.TextOptions{Reason: ct.ReasonFocus})
		r.spoken = o.Cache()
	} else {
		r.enterAncestors(anc, level)
		r.speakFocus(ctx, a)
		r.speak(start, end, speech.TextOptions{Reason: ct.ReasonOnlyCache})
	}
	d.caret, d.lastMoveWasFocus = start, true
	r.reportMode()
}

// nodeFor finds an object's place in the buffer. Items of lists, combo boxes and
// trees are not rendered, and are found through their container.
func (d *document) nodeFor(a *ia2.Accessible) *vbuf.Node {
	if n := d.buf.ByID[a.ID]; n != nil {
		return n
	}
	for p := a.Parent; p != nil; p = p.Parent {
		switch p.Role {
		case ia2.RoleSystemList, ia2.RoleSystemCombobox, ia2.RoleSystemGrouping, ia2.RoleSystemOutline, ia2.RoleSystemOutlineitem:
		default:
			return nil
		}
		if n := d.buf.ByID[p.ID]; n != nil {
			return n
		}
	}
	return nil
}

// focusChanges announces property changes of the focused object.
func (r *Reader) focusChanges(a *ia2.Accessible) {
	o := r.object(a)
	now := o.Cache()
	if now == r.spoken {
		return
	}
	if a.ID != r.cur.root {
		r.say("speech", r.speaker.Changes(o, r.spoken))
	}
	r.spoken = now
}

// ancestorChanges announces state changes of the containers around the focus, such as
// a column header sorted by the button inside it.
func (r *Reader) ancestorChanges(a *ia2.Accessible, old *ia2.Tree) {
	for p := a.Parent; p != nil; p = p.Parent {
		was := old.ByID[p.ID]
		if was == nil {
			continue
		}
		o, b := r.object(p), r.object(was)
		if o.States != b.States {
			now := o.Cache()
			now.States = b.States
			r.say("speech", r.speaker.Changes(o, now))
		}
	}
}

func (r *Reader) reportMode() {
	if r.cur.passThrough == r.lastMode {
		return
	}
	r.lastMode = r.cur.passThrough
	if r.lastMode {
		r.message("Focus mode")
	} else {
		r.message("Browse mode")
	}
}

var alwaysPassThrough = map[ct.Role]bool{
	ct.RoleCombobox: true, ct.RoleEditabletext: true, ct.RoleList: true, ct.RoleListitem: true, ct.RoleSlider: true,
	ct.RoleTabcontrol: true, ct.RoleMenubar: true, ct.RolePopupmenu: true, ct.RoleTreeview: true, ct.RoleTreeviewitem: true,
	ct.RoleSpinbutton: true, ct.RoleTablerow: true, ct.RoleTablecell: true, ct.RoleTablerowheader: true, ct.RoleTablecolumnheader: true,
}

var passThroughOnFocus = map[ct.Role]bool{
	ct.RoleListitem: true, ct.RoleRadiobutton: true, ct.RoleTab: true, ct.RoleMenuitem: true,
	ct.RoleRadiomenuitem: true, ct.RoleCheckmenuitem: true,
}

// shouldPassThrough decides between focus mode and browse mode for an object.
// ReasonNone means the user asked to interact with it.
func (r *Reader) shouldPassThrough(a *ia2.Accessible, reason ct.Reason) bool {
	d := r.cur
	if reason != ct.ReasonNone && (d.disableAuto ||
		reason == ct.ReasonFocus && !r.Config.AutoPassThroughOnFocusChange ||
		reason == ct.ReasonCaret && !r.Config.AutoPassThroughOnCaretMove) {
		return d.passThrough
	}
	if reason == ct.ReasonQuickNav {
		return false
	}
	o := r.object(a)
	st, role := o.States, o.Role
	if st.Has(ct.StateEditable) && !st.Has(ct.StateUnavailable) {
		return true
	}
	if !st.Has(ct.StateFocusable) && !st.Has(ct.StateFocused) && role != ct.RolePopupmenu {
		return false
	}
	if st.Has(ct.StateReadonly) {
		if role == ct.RoleListitem && st.Has(ct.StateFocused) && a.Parent != nil {
			if p := r.object(a.Parent); p.Role == ct.RoleList && p.States.Has(ct.StateFocusable) {
				return true
			}
		}
		switch role {
		case ct.RoleEditabletext, ct.RoleCombobox, ct.RoleTablerow, ct.RoleTablecell, ct.RoleTablerowheader, ct.RoleTablecolumnheader:
		default:
			return false
		}
	}
	if alwaysPassThrough[role] || st.Has(ct.StateEditable) {
		return true
	}
	if reason == ct.ReasonFocus {
		if passThroughOnFocus[role] {
			return true
		}
		for p := a; p != nil && p.ID != d.root; p = p.Parent {
			if p.Role == ia2.RoleSystemToolbar {
				return true
			}
		}
	}
	return false
}

// speak reads part of the buffer.
func (r *Reader) speak(start, end int, o speech.TextOptions) {
	for _, seq := range r.speaker.Text(r.cur.buf.Commands(start, end), o) {
		r.say("speech", seq)
	}
}

// --- live regions ------------------------------------------------------------

// liveRegions ports ia2LiveRegions.cpp. Chromium coalesces changes before it sends
// events, so comparing two snapshots sees what NVDA would see, except for text that
// appears and disappears between them.
func (r *Reader) liveRegions(old *ia2.Tree) {
	said := map[ax.ID]bool{}
	for _, a := range order(r.tree.Root) {
		was := old.ByID[a.ID]
		if a.Role == ia2.RoleSystemAlert && (was == nil || strings.TrimSpace(textinfo.TextFrom(was)) == "") && !a.Contains(r.Focus()) {
			if strings.TrimSpace(textinfo.TextFrom(a)) != "" {
				r.say("alert", r.speaker.Object(r.object(a), ct.ReasonFocus))
				for _, d := range order(a) {
					said[d.ID] = true
				}
			}
			continue
		}
		live := a.Attrs["container-live"]
		if was == nil || said[a.ID] || (live != "polite" && live != "assertive") || a.Is(ia2.StateInvisible) ||
			a.Is2(ia2.State2Editable) || a.Attrs["container-busy"] == "true" || !r.Config.ReportDynamicContentChanges {
			continue
		}
		relevant := a.Attrs["container-relevant"]
		additions := relevant == "" || relevant == "all" || strings.Contains(relevant, "additions")
		text := relevant == "" || relevant == "all" || strings.Contains(relevant, "text")
		if !additions && !text {
			continue
		}
		added := newText(was, a, additions, text)
		renamed := text && a.Name != was.Name && a.Name != "" && a.Attrs["explicit-name"] == "true"
		if strings.TrimSpace(added) == "" && !renamed {
			continue
		}
		if atomic := atomicRegion(a); atomic != nil {
			if said[atomic.ID] {
				continue
			}
			for _, d := range order(atomic) {
				said[d.ID] = true
			}
			added = textinfo.TextFrom(atomic)
		} else if strings.TrimSpace(added) == "" {
			added = a.Name
		}
		if t := strings.Join(strings.Fields(added), " "); t != "" {
			r.out = append(r.out, Utterance{"live", t})
		}
	}
}

func atomicRegion(a *ia2.Accessible) *ia2.Accessible {
	for p := a; p != nil && (p == a || p.Attrs["container-live"] != ""); p = p.Parent {
		if p.Attrs["atomic"] == "true" {
			return p
		}
	}
	return nil
}

// newText ports IAccessibleText::newText: the inserted part of an object's text,
// with the content of inserted objects.
func newText(was, now *ia2.Accessible, objects, text bool) string {
	type item struct {
		r    rune
		link *ia2.Accessible
	}
	flat := func(a *ia2.Accessible) []item {
		var out []item
		i := 0
		for _, c := range a.Text {
			it := item{r: c}
			if c == ia2.EmbeddedObject && i < len(a.Links) {
				it.link = a.Links[i]
				i++
			}
			out = append(out, it)
		}
		return out
	}
	same := func(x, y item) bool {
		return x.r == y.r && (x.link == nil) == (y.link == nil) && (x.link == nil || x.link.ID == y.link.ID)
	}
	// Ported from AXPlatformNodeBase::ComputeHypertextRemovedAndInserted: text nodes
	// are replaced as a whole, so the common part ends at an embedded object.
	a, b := flat(was), flat(now)
	isText := func(x []item, i int) bool { return i >= 0 && i < len(x) && x[i].link == nil }
	p := 0
	for i := 0; i < len(a) && i < len(b) && same(a[i], b[i]); {
		i++
		if !isText(a, i) && !isText(b, i) {
			p = i
		}
	}
	s := 0
	for i := 0; p+i < len(a) && p+i < len(b) && same(a[len(a)-1-i], b[len(b)-1-i]); {
		i++
		if !isText(a, len(a)-1-i) && !isText(b, len(b)-1-i) {
			s = i
		}
	}
	var out strings.Builder
	for _, it := range b[p : len(b)-s] {
		switch {
		case it.link != nil && objects && it.link.Attrs["live"] != "off":
			out.WriteString(textinfo.TextFrom(it.link))
		case it.link == nil && text:
			out.WriteRune(it.r)
		}
	}
	return out.String()
}

func order(a *ia2.Accessible) []*ia2.Accessible {
	if a == nil {
		return nil
	}
	out := []*ia2.Accessible{a}
	for _, c := range a.Children {
		out = append(out, order(c)...)
	}
	return out
}
