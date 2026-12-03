package browser

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nvda-web/internal/ax"
	"nvda-web/internal/browser/browsertest"
)

func openPage(t *testing.T, html string) (*Page, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	p, err := Open(context.Background(), Options{})
	if err != nil {
		browsertest.Unavailable(t, err)
	}
	t.Cleanup(p.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<!doctype html><title>T</title>"+strings.ReplaceAll(html, "HOST", r.Host))
	}))
	t.Cleanup(srv.Close)
	if err := p.Navigate(ctx, srv.URL); err != nil {
		t.Fatal(err)
	}
	return p, ctx
}

func find(t *ax.Tree, role, name string) *ax.Node {
	for _, n := range t.Nodes {
		if n.Role == role && n.Name == name && !n.Ignored {
			return n
		}
	}
	return nil
}

func TestSnapshotFramesAndShadowDOM(t *testing.T) {
	// 127.0.0.1 and localhost are different sites, so the second frame is out of process.
	p, ctx := openPage(t, `<button>top</button>
		<iframe srcdoc="<button>same-process</button>"></iframe>
		<iframe src="data:text/html,<button>opaque</button>"></iframe>
		<div id=h></div><script>
		document.getElementById('h').attachShadow({mode:'closed'}).innerHTML='<button>shadow</button>';
		if (location.hostname === '127.0.0.1' && window === top) {
			const f = document.createElement('iframe');
			f.src = location.href.replace('127.0.0.1', 'localhost') + 'cross';
			document.body.append(f);
		}</script>`)
	tree, err := p.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"top", "same-process", "opaque", "shadow"} {
		if find(tree, "button", name) == nil {
			t.Errorf("button %q missing from snapshot", name)
		}
	}
	tops, cross := 0, false
	for _, n := range tree.Nodes {
		if n.Role == "button" && n.Name == "top" {
			tops++
			for a := n; a != nil; a = a.Parent {
				cross = cross || a.Role == "Iframe"
			}
		}
	}
	if tops != 2 || !cross {
		t.Errorf("cross-origin frame not stitched in: %d copies of the top button, inside iframe=%v, incomplete=%v", tops, cross, tree.Incomplete)
	}
}

func TestKeyboardAndCaret(t *testing.T) {
	p, ctx := openPage(t, `<input aria-label=a value="hello world"><button onclick="document.title='clicked'">go</button>`)
	for _, k := range []string{"tab", "home", "control+rightArrow"} {
		if err := p.PressKey(ctx, k); err != nil {
			t.Fatal(err)
		}
	}
	tree, err := p.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f := tree.Focus()
	if f == nil || f.Name != "a" {
		t.Fatalf("focus = %+v, want the input", f)
	}
	c, err := p.Caret(ctx, f.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Field || c.Start < 5 || c.Start > 6 {
		t.Errorf("caret = %+v, want start of the second word", c)
	}
	p.Type(ctx, "X")
	p.PressKey(ctx, "tab")
	p.PressKey(ctx, "enter")
	p.Settle(ctx)
	if title, _ := Eval[string](ctx, p, "document.title"); title != "clicked" {
		t.Errorf("enter did not activate the button, title = %q", title)
	}
	if v, _ := Eval[string](ctx, p, "document.querySelector('input').value"); !strings.Contains(v, "X") {
		t.Errorf("typed text missing: %q", v)
	}
}

func TestStaleReferences(t *testing.T) {
	p, ctx := openPage(t, `<button id=b>x</button>`)
	tree, _ := p.Snapshot(ctx)
	id := find(tree, "button", "x").ID
	tree, _ = p.Snapshot(ctx)
	if find(tree, "button", "x").ID != id {
		t.Error("IDs must be stable between snapshots")
	}
	if _, err := Eval[any](ctx, p, "document.getElementById('b').remove()"); err != nil {
		t.Log(err)
	}
	if err := p.SetFocus(ctx, id); err == nil {
		t.Error("focusing a removed element must fail")
	}
	p.Navigate(ctx, "data:text/html,<button>x</button>")
	p.Snapshot(ctx)
	if err := p.SetFocus(ctx, id); !errors.Is(err, ErrStale) {
		t.Errorf("after navigation err = %v, want ErrStale", err)
	}
}

func TestDialogsDoNotBlock(t *testing.T) {
	p, ctx := openPage(t, `<button onclick="alert('hi'); document.title = String(confirm('delete?'))">x</button>`)
	p.PressKey(ctx, "tab")
	p.PressKey(ctx, "enter")
	p.Settle(ctx)
	d := p.TakeDialogs()
	if len(d) != 2 || d[0].Message != "hi" || d[1].Accepted {
		t.Errorf("dialogs = %+v; want an alert and a dismissed confirm", d)
	}
}
