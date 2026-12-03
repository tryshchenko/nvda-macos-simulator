package browser

import (
	"context"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/input"
	cdpruntime "github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"nvda-web/internal/ax"
)

type namedKey struct {
	key, code string
	vk        int64
	text      string
}

// Key names follow NVDA's gesture syntax.
var namedKeys = map[string]namedKey{
	"tab":          {"Tab", "Tab", 9, ""},
	"enter":        {"Enter", "Enter", 13, "\r"},
	"space":        {" ", "Space", 32, " "},
	"escape":       {"Escape", "Escape", 27, ""},
	"backspace":    {"Backspace", "Backspace", 8, ""},
	"delete":       {"Delete", "Delete", 46, ""},
	"uparrow":      {"ArrowUp", "ArrowUp", 38, ""},
	"downarrow":    {"ArrowDown", "ArrowDown", 40, ""},
	"leftarrow":    {"ArrowLeft", "ArrowLeft", 37, ""},
	"rightarrow":   {"ArrowRight", "ArrowRight", 39, ""},
	"home":         {"Home", "Home", 36, ""},
	"end":          {"End", "End", 35, ""},
	"pageup":       {"PageUp", "PageUp", 33, ""},
	"pagedown":     {"PageDown", "PageDown", 34, ""},
	"applications": {"ContextMenu", "ContextMenu", 93, ""},
}

func init() {
	for i := 1; i <= 12; i++ {
		n := fmt.Sprintf("F%d", i)
		namedKeys[strings.ToLower(n)] = namedKey{n, n, int64(111 + i), ""}
	}
}

// macCommands reproduces Windows/Linux editing keys on macOS, where Chromium leaves
// them to the system text input layer and synthetic events would do nothing.
var macCommands = map[string]string{
	"leftarrow": "MoveLeft", "rightarrow": "MoveRight", "uparrow": "MoveUp", "downarrow": "MoveDown",
	"home": "MoveToBeginningOfLine", "end": "MoveToEndOfLine",
	"control+leftarrow": "MoveWordLeft", "control+rightarrow": "MoveWordRight",
	"control+home": "MoveToBeginningOfDocument", "control+end": "MoveToEndOfDocument",
	"backspace": "DeleteBackward", "delete": "DeleteForward",
	"control+backspace": "DeleteWordBackward", "control+delete": "DeleteWordForward",
	"control+a": "SelectAll",
}

// Keys lists the named keys PressKey accepts, besides single characters.
func Keys() []string { return slices.Sorted(maps.Keys(namedKeys)) }

// PressKey sends one trusted key press, such as "tab", "shift+tab", "control+home" or "a".
func (p *Page) PressKey(ctx context.Context, gesture string) error {
	parts := strings.Split(gesture, "+")
	if strings.HasSuffix(gesture, "+") && len(gesture) > 1 { // "control++"
		parts = append(strings.Split(strings.TrimSuffix(gesture, "++"), "+"), "+")
	}
	var mods int64
	for _, m := range parts[:len(parts)-1] {
		switch strings.ToLower(m) {
		case "alt":
			mods |= int64(kb.ModifierAlt)
		case "control", "ctrl":
			mods |= int64(kb.ModifierCtrl)
		case "meta", "windows", "command":
			mods |= int64(kb.ModifierMeta)
		case "shift":
			mods |= int64(kb.ModifierShift)
		default:
			return fmt.Errorf("unknown modifier %q in %q", m, gesture)
		}
	}
	main := parts[len(parts)-1]
	c, done := with(ctx, p.ctx)
	defer done()

	k, ok := namedKeys[strings.ToLower(main)]
	if !ok {
		if utf8.RuneCountInString(main) != 1 {
			return fmt.Errorf("unknown key %q; use a single character or one of %s", main, strings.Join(Keys(), ", "))
		}
		r, _ := utf8.DecodeRuneInString(main)
		return p.sendRune(c, r, mods, gesture)
	}
	ev := input.DispatchKeyEventParams{
		Type: input.DispatchKeyEventTypeRawKeyDown, Key: k.key, Code: k.code,
		WindowsVirtualKeyCode: k.vk, NativeVirtualKeyCode: k.vk, Modifiers: mods,
	}
	if k.text != "" && mods&^int64(kb.ModifierShift) == 0 {
		ev.Type, ev.Text, ev.UnmodifiedText = input.DispatchKeyEventTypeKeyDown, k.text, k.text
	}
	p.platform(&ev, gesture)
	return p.downUp(c, ev)
}

func (p *Page) sendRune(c context.Context, r rune, mods int64, gesture string) error {
	if mods&^int64(kb.ModifierShift) == 0 {
		for _, ev := range kb.Encode(r) {
			ev.Modifiers |= mods
			if _, err := chromedp.Call(c, input.DispatchKeyEvent, *ev); err != nil {
				return err
			}
		}
		return nil
	}
	ev := *kb.Encode(r)[0]
	ev.Type = input.DispatchKeyEventTypeRawKeyDown
	ev.Modifiers |= mods
	p.platform(&ev, gesture)
	return p.downUp(c, ev)
}

func (p *Page) platform(ev *input.DispatchKeyEventParams, gesture string) {
	if runtime.GOOS != "darwin" {
		return
	}
	ev.NativeVirtualKeyCode = 0
	g := strings.ToLower(strings.ReplaceAll(gesture, "ctrl+", "control+"))
	base := strings.TrimPrefix(strings.ReplaceAll(g, "shift+", ""), "+")
	if cmd, ok := macCommands[base]; ok {
		if strings.Contains(g, "shift+") && strings.HasPrefix(cmd, "Move") {
			cmd += "AndModifySelection"
		}
		ev.Commands = []string{cmd}
	}
}

func (p *Page) downUp(c context.Context, ev input.DispatchKeyEventParams) error {
	if _, err := chromedp.Call(c, input.DispatchKeyEvent, ev); err != nil {
		return err
	}
	ev.Type, ev.Text, ev.UnmodifiedText, ev.Commands = input.DispatchKeyEventTypeKeyUp, "", "", nil
	_, err := chromedp.Call(c, input.DispatchKeyEvent, ev)
	return err
}

// Type enters text one trusted key press at a time.
func (p *Page) Type(ctx context.Context, text string) error {
	c, done := with(ctx, p.ctx)
	defer done()
	for _, r := range text {
		if err := p.sendRune(c, r, 0, string(r)); err != nil {
			return err
		}
	}
	return nil
}

// Caret is the insertion point and selection in the focused editable element.
type Caret struct {
	// Field is set for <input> and <textarea>: Text is its value and the offsets
	// are in UTF-16 units within it.
	Field      bool   `json:"field"`
	Text       string `json:"text"`
	Start, End int
	// Node and Offset locate the caret inside rich text (contenteditable).
	Node   ax.ID `json:"-"`
	Offset int   `json:"-"`
	// Selected is the selected text.
	Selected string `json:"selected"`
}

type caretJS struct {
	Field    bool   `json:"field"`
	Text     string `json:"text"`
	Start    int    `json:"start"`
	End      int    `json:"end"`
	Offset   int    `json:"offset"`
	Selected string `json:"selected"`
}

// selectionNode returns the node holding the selection's focus point.
const caretFn = `function() {
	const el = this;
	if (el instanceof HTMLTextAreaElement || el instanceof HTMLInputElement) {
		let s = null, e = null;
		try { s = el.selectionStart; e = el.selectionEnd; } catch (_) {}
		if (s === null) s = e = el.value.length;
		const masked = el.type === 'password' ? '•'.repeat(el.value.length) : el.value;
		return {field: true, text: masked, start: s, end: e, selected: masked.slice(s, e)};
	}
	const root = el.getRootNode();
	const sel = (root.getSelection ? root : el.ownerDocument).getSelection();
	return {field: false, offset: sel ? sel.focusOffset : 0, selected: sel ? sel.toString() : ''};
}`

const caretNodeFn = `function() {
	const root = this.getRootNode();
	const sel = (root.getSelection ? root : this.ownerDocument).getSelection();
	if (!sel || !sel.focusNode) return this;
	let n = sel.focusNode, o = sel.focusOffset;
	if (n.nodeType === Node.ELEMENT_NODE && n.childNodes[o]) {
		n = n.childNodes[o];
		while (n.firstChild) n = n.firstChild;
	}
	return n;
}`

// Caret reads the caret in the given (focused) element.
func (p *Page) Caret(ctx context.Context, id ax.ID) (*Caret, error) {
	js, err := callOn[caretJS](ctx, p, id, caretFn)
	if err != nil {
		return nil, err
	}
	out := &Caret{Field: js.Field, Text: js.Text, Start: js.Start, End: js.End, Offset: js.Offset, Selected: js.Selected}
	if js.Field {
		return out, nil
	}
	base, backend, err := p.resolve(id)
	if err != nil {
		return nil, err
	}
	c, done := with(ctx, base)
	defer done()
	obj, err := chromedp.Call(c, dom.ResolveNode, dom.ResolveNodeParams{BackendNodeID: backend})
	if err != nil {
		return nil, staleIfGone(id, err)
	}
	res, err := chromedp.Call(c, cdpruntime.CallFunctionOn, cdpruntime.CallFunctionOnParams{
		FunctionDeclaration: caretNodeFn, ObjectID: obj.Object.ObjectID,
	})
	if err != nil {
		return nil, err
	}
	desc, err := chromedp.Call(c, dom.DescribeNode, dom.DescribeNodeParams{ObjectID: res.Result.ObjectID})
	if err != nil {
		return nil, err
	}
	out.Node = p.idFor(id, desc.Node.BackendNodeID)
	return out, nil
}

// idFor returns the ID of a node in the same process as sibling.
func (p *Page) idFor(sibling ax.ID, backend cdp.BackendNodeID) ax.ID {
	k := p.nodes[sibling]
	k.backend = backend
	return p.ids[k]
}
