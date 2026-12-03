package audit

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"nvda-web/internal/ax"
	"nvda-web/internal/browser"
	"nvda-web/internal/browser/browsertest"
	"nvda-web/internal/engine"
)

type env struct {
	*engine.Session
	ctx context.Context
	url string
}

func start(t *testing.T) *env {
	t.Helper()
	s, err := engine.Open(context.Background(), browser.Options{})
	if err != nil {
		browsertest.Unavailable(t, err)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir("testdata")))
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	t.Cleanup(func() { cancel(); s.Close(); srv.Close() })
	return &env{s, ctx, srv.URL}
}

func (e *env) open(t *testing.T, page string) {
	t.Helper()
	if err := e.Navigate(e.ctx, e.url+"/"+page); err != nil {
		t.Fatal(err)
	}
}

func (e *env) byID(t *testing.T, id string) ax.ID {
	t.Helper()
	for _, el := range e.Reader.Tree().Source.Elements {
		if el.Attr("id") == id {
			return el.ID
		}
	}
	t.Fatalf("no element #%s", id)
	return 0
}

func rules(fs []Finding) []string {
	var out []string
	for _, f := range fs {
		if !slices.Contains(out, f.Rule) {
			out = append(out, f.Rule)
		}
	}
	slices.Sort(out)
	return out
}

func problems(fs []Finding) (out []Finding) {
	for _, f := range fs {
		if f.Status == Confirmed || f.Status == Suspected {
			out = append(out, f)
		}
	}
	return out
}

func TestAccessiblePageIsClean(t *testing.T) {
	e := start(t)
	e.open(t, "good.html")
	r, stops, err := Run(e.ctx, e.Session, Options{Keyboard: true, Reflow: true, Axe: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range problems(r.Findings) {
		t.Errorf("false positive %s: %s (%+v)", f.Rule, f.Observed, f.Element)
	}
	if len(stops) != 8 {
		t.Errorf("%d tab stops, want 8: %+v", len(stops), stops)
	}
	e.open(t, "good.html")
	log, fs, err := Dialog(e.ctx, e.Session, e.byID(t, "open"))
	if err != nil || len(problems(fs)) > 0 {
		t.Errorf("dialog: %v %+v", err, fs)
	}
	if !strings.Contains(strings.Join(log, "\n"), "Delivery  dialog") {
		t.Errorf("the dialog was not announced: %q", log)
	}
	for id, want := range map[string]string{"add": "Added to basket", "send": "Enter your name"} {
		e.open(t, "good.html")
		log, fs, err := Activate(e.ctx, e.Session, e.byID(t, id), "enter", time.Second)
		if err != nil || len(fs) > 0 || !strings.Contains(strings.Join(log, "\n"), want) {
			t.Errorf("%s: err=%v findings=%+v log=%q", id, err, fs, log)
		}
	}
}

func TestStaticRules(t *testing.T) {
	e := start(t)
	e.open(t, "bad-static.html")
	r, _, err := Run(e.ctx, e.Session, Options{Reflow: true})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"broken-reference", "container-name", "contrast", "control-name", "empty-heading", "error-association", "hidden-focus",
		"image-name", "mouse-only", "page-language", "page-title", "placeholder-label", "positive-tabindex", "reflow", "role-not-focusable",
		"table-headers", "zoom-disabled"}
	if got := rules(problems(r.Findings)); !slices.Equal(got, want) {
		t.Errorf("rules\n got %v\nwant %v", got, want)
	}
	for _, f := range r.Findings {
		if f.URL == "" || f.Expected == "" || f.Observed == "" || len(f.Steps) == 0 || f.Severity.Rank() < 0 {
			t.Errorf("incomplete finding: %+v", f)
		}
	}
}

func TestKeyboardRules(t *testing.T) {
	e := start(t)
	for page, want := range map[string][]string{
		"bad-trap.html":  {"keyboard-trap"},
		"bad-loop.html":  {"keyboard-trap"},
		"bad-focus.html": {"focus-offscreen", "focus-visible"},
	} {
		e.open(t, page)
		_, fs, err := Keyboard(e.ctx, e.Session, 0)
		if got := rules(fs); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: err=%v rules=%v want %v\n%+v", page, err, got, want, fs)
		}
		for _, f := range fs {
			if f.Status != Confirmed {
				t.Errorf("%s: %s is %s, want confirmed", page, f.Rule, f.Status)
			}
		}
	}
	if len(e.Reader.Assisted) > 0 {
		t.Errorf("the keyboard audit bypassed the keyboard: %v", e.Reader.Assisted)
	}
}

func TestInteractionRules(t *testing.T) {
	e := start(t)
	e.open(t, "bad-dialog.html")
	_, fs, err := Dialog(e.ctx, e.Session, e.byID(t, "open"))
	want := []string{"container-name", "dialog-contain", "dialog-escape", "dialog-focus"}
	if got := rules(fs); err != nil || !slices.Equal(got, want) {
		t.Errorf("dialog: err=%v rules=%v want %v", err, got, want)
	}
	e.open(t, "bad-status.html")
	_, fs, err = Activate(e.ctx, e.Session, e.byID(t, "save"), "enter", 300*time.Millisecond)
	if got := rules(fs); err != nil || !slices.Equal(got, []string{"silent-change"}) {
		t.Errorf("status: err=%v rules=%v", err, got)
	}
}

// TestLivePatterns covers false positives met on public websites.
func TestLivePatterns(t *testing.T) {
	e := start(t)
	e.open(t, "live-patterns.html")
	var got []string
	for _, f := range problems(Static(e.Reader.Tree())) {
		got = append(got, fmt.Sprintf("%s %s %s", f.Status, f.Rule, f.Element.Path))
		if f.Rule == "control-name" && (!strings.Contains(f.Observed, `"vote id=1"`) || !strings.Contains(f.Observed, `"upvote"`)) {
			t.Errorf("observed %q", f.Observed)
		}
	}
	slices.Sort(got)
	want := []string{"confirmed contrast p#visible", "suspected control-name a#vote"}
	if !slices.Equal(got, want) {
		t.Errorf("findings\n got %q\nwant %q", got, want)
	}
}
