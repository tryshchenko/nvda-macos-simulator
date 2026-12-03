package ia2_test

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"nvda-web/internal/browser"
	"nvda-web/internal/browser/browsertest"
	"nvda-web/internal/ia2"
)

var (
	update  = flag.Bool("update", false, "rewrite the golden baseline")
	verbose = flag.String("show", "", "print a diff for this fixture, such as aria/aria-switch")
)

const (
	corpus   = "testdata/chromium"
	baseline = "testdata/chromium/baseline.txt"
)

type goldenLine struct {
	depth  int
	role   string
	name   string
	tokens []string
	hyper  string
	raw    string
}

var (
	lineRE  = regexp.MustCompile(`^(\+*)([A-Za-z0-9_]+)(.*)$`)
	nameRE  = regexp.MustCompile(` name='((?:[^'\\]|'(?:[^ ])|\\.)*)'(?: |$)`)
	hyperRE = regexp.MustCompile(` ia2_hypertext='(.*?)'(?: [a-zA-Z_]|$)`)
	quoted  = regexp.MustCompile(` [A-Za-z0-9_:-]+='(?:[^']|'[^ ])*'`)
	objRE   = regexp.MustCompile(`<obj\d+>`)
)

func parseGolden(data string) []goldenLine {
	var out []goldenLine
	for _, l := range strings.Split(strings.TrimSpace(data), "\n") {
		l = strings.TrimRight(l, "\r")
		if strings.HasPrefix(l, "<-- End") {
			break
		}
		m := lineRE.FindStringSubmatch(l)
		if m == nil || strings.HasPrefix(l, "#") {
			continue
		}
		g := goldenLine{depth: len(m[1]) / 2, role: m[2], raw: l}
		if n := nameRE.FindStringSubmatch(l); n != nil {
			g.name = unescape(n[1])
		}
		if h := hyperRE.FindStringSubmatch(l); h != nil {
			g.hyper = unescape(h[1])
		}
		g.tokens = strings.Fields(quoted.ReplaceAllString(m[3], ""))
		out = append(out, g)
	}
	// Table columns and the header container exist only in Chromium's platform tree;
	// CDP does not report them, and they never hold content.
	var kept []goldenLine
	for i := 0; i < len(out); i++ {
		if out[i].role == "ROLE_SYSTEM_COLUMN" ||
			(out[i].role == "IA2_ROLE_SECTION" && i > 0 && out[i-1].role == "ROLE_SYSTEM_COLUMN" && out[i-1].depth == out[i].depth) {
			continue
		}
		kept = append(kept, out[i])
	}
	return kept
}

// unchecked attributes are ones NVDA's browser support never reads.
var unchecked = map[string]bool{
	"has-actions": true, "text-input-type": true, "offset": true, "details-from": true, "ispopup": true,
	"datetime": true, "table-cell-index": true, "link-target": true, "maxlength": true, "html-input-name": true,
	"auto-generated": true, "text-position": true, "braillelabel": true, "valuetext": true, "coltext": true,
	"rowtext": true, "colspan": true, "rowspan": true, "tag": true,
	// Set on containers, where NVDA has no use for it.
	"setsize": true,
}

func unescape(s string) string {
	s = strings.ReplaceAll(s, "<newline>", "\n")
	if u, err := url.PathUnescape(s); err == nil {
		return u
	}
	return s
}

// check compares the dump with the live tree and returns the first difference.
func check(want []goldenLine, root *ia2.Accessible, noNames bool) string {
	type item struct {
		a     *ia2.Accessible
		depth int
	}
	var got []item
	var walk func(a *ia2.Accessible, d int)
	walk = func(a *ia2.Accessible, d int) {
		if a == nil {
			return
		}
		got = append(got, item{a, d})
		for _, c := range a.Children {
			walk(c, d+1)
		}
	}
	walk(root, 0)
	for i := 0; i < max(len(want), len(got)); i++ {
		if i >= len(got) {
			return fmt.Sprintf("missing: %s", want[i].raw)
		}
		a := got[i].a
		ours := fmt.Sprintf("%s%s name=%q %v", strings.Repeat("++", got[i].depth), a.Role, a.Name, a.StateNames())
		if i >= len(want) {
			return "extra: " + ours
		}
		w := want[i]
		if w.depth != got[i].depth || w.role != a.Role.String() || (w.name != a.Name && !noNames) {
			return fmt.Sprintf("want %s\n\t got %s", w.raw, ours)
		}
		if w.hyper != "" {
			h := objRE.ReplaceAllString(w.hyper, "\uFFFC")
			if h != a.Text {
				return fmt.Sprintf("hypertext: want %q got %q at %s", h, a.Text, w.raw)
			}
		}
		for _, tok := range w.tokens {
			if k, v, ok := strings.Cut(tok, ":"); ok {
				if !unchecked[k] && a.Attrs[k] != unescape(v) && !strings.Contains(a.Attrs[k], " ") {
					return fmt.Sprintf("attribute: want %s got %q at %s", tok, a.Attrs[k], w.raw)
				}
				continue
			}
			if tok == strings.ToUpper(tok) && !strings.Contains(tok, "=") && !slices.Contains(a.StateNames(), tok) {
				return fmt.Sprintf("state: want %s got %v at %s", tok, a.StateNames(), w.raw)
			}
		}
	}
	return ""
}

// TestChromiumGoldens compares the layer with what Chromium exposes on Windows.
// The baseline lists fixtures that match; losing one of them is a failure.
func TestChromiumGoldens(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	p, err := browser.Open(context.Background(), browser.Options{})
	if err != nil {
		browsertest.Unavailable(t, err)
	}
	defer p.Close()
	srv := httptest.NewServer(http.FileServer(http.Dir(corpus)))
	defer srv.Close()

	files, _ := filepath.Glob(corpus + "/*/*-expected-win.txt")
	var passed, failed []string
	for _, f := range files {
		rel, _ := filepath.Rel(corpus, f)
		name := strings.TrimSuffix(filepath.ToSlash(rel), "-expected-win.txt")
		if *verbose != "" && name != *verbose {
			continue
		}
		data, _ := os.ReadFile(f)
		page, _ := os.ReadFile(filepath.Join(corpus, name+".html"))
		diff := func() string {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			if err := p.Navigate(ctx, srv.URL+"/"+name+".html"); err != nil {
				return err.Error()
			}
			snap, err := p.Snapshot(ctx)
			if err != nil {
				return err.Error()
			}
			return check(parseGolden(string(data)), ia2.Build(snap).Root, strings.Contains(string(page), "@WIN-DENY:name*"))
		}()
		if diff == "" {
			passed = append(passed, name)
		} else {
			failed = append(failed, name)
			if *verbose != "" || *update {
				t.Logf("%s:\n\t%s", name, diff)
			}
		}
	}
	t.Logf("Chromium IA2 goldens: %d match, %d differ, %d total", len(passed), len(failed), len(files))
	if *verbose != "" {
		return
	}
	if *update {
		os.WriteFile(baseline, []byte(strings.Join(passed, "\n")+"\n"), 0o644)
		return
	}
	known, _ := os.ReadFile(baseline)
	for _, name := range strings.Fields(string(known)) {
		if slices.Contains(failed, name) {
			t.Errorf("regression: %s used to match; run with -show=%s", name, name)
		}
	}
}
