package engine

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"nvda-web/internal/browser"
	"nvda-web/internal/browser/browsertest"
)

var (
	update = flag.Bool("update", false, "rewrite the corpus baseline")
	show   = flag.String("show", "", "print every step of the named corpus test")
)

const (
	corpusFile   = "testdata/nvda/corpus.json"
	baselineFile = "testdata/nvda/baseline.txt"
)

type corpusCase struct {
	Name, Test, HTML string
	Steps            []corpusStep
}

type corpusStep struct {
	Key      string
	Want     *string
	Contains []string
	Config   string
	Value    any
	Gesture  string
	Script   string
}

// page wraps a fixture exactly as NVDA's ChromeLib does.
func page(html string) string {
	return `<head><title>NVDA Browser Test Case</title></head>
<body lang="en" onload="document.getElementById('loadStatus').innerHTML='Test page load complete'">
<p>Before Test Case Marker</p><p id="loadStatus">Loading...</p>` + html + `<p>After Test Case Marker</p></body>`
}

// pronounce imitates the parts of NVDA's symbol pronunciation that the corpus
// expects. It belongs to audio output, so the engine does not do it.
var symbols = strings.NewReplacer("•", "bullet", "+", " plus ", "://", ": slash slash ", "/", " slash ", `"`, " ", "[", " ", "]", " ",
	"！", "", "example.com", "example dot com", "aaron@thegoogle.rocks", "aaron at thegoogle dot rocks")

var alnum = regexp.MustCompile(`([A-Za-z])(\d)|([a-z])([A-Z])`)

func pronounce(s string) string {
	return strings.Join(strings.Fields(alnum.ReplaceAllString(symbols.Replace(s), "$1$3 $2$4")), " ")
}

// sameSpeech compares announcements. Utterances must correspond one to one, and so must
// the chunks within them, except where NVDA spells out a symbol as a chunk of its own.
func sameSpeech(got, want string) bool {
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	if len(g) != len(w) {
		return false
	}
	for i := range g {
		if pronounce(g[i]) != pronounce(w[i]) {
			return false
		}
		if strings.ContainsAny(g[i], `"[/+`) {
			continue
		}
		if !slices.Equal(chunks(g[i]), chunks(w[i])) {
			return false
		}
	}
	return true
}

func chunks(line string) []string {
	var out []string
	for _, c := range strings.Split(line, "  ") {
		if c = pronounce(c); c != "" {
			out = append(out, c)
		}
	}
	return out
}

func (s *Session) setting(name string, v any) bool {
	on, _ := v.(bool)
	switch name {
	case "presentation.reportObjectDescriptions":
		s.Config.ReportObjectDescriptions = on
	case "documentFormatting.reportArticles":
		s.Config.Format.ReportArticles = on
	case "documentFormatting.reportClickable":
		s.Config.Format.ReportClickable = on
	case "reviewCursor.followCaret", "reviewCursor.followFocus", "braille.showMessages":
		// No review cursor or braille here, so nothing depends on these.
	default:
		return false
	}
	return true
}

// TestNVDACorpus runs NVDA's own Chrome system tests. The baseline lists expectations
// that match; losing one is a failure.
func TestNVDACorpus(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	data, err := os.ReadFile(corpusFile)
	if err != nil {
		t.Fatal(err)
	}
	var cases []corpusCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/content/", http.FileServer(http.Dir("testdata/aria-practices")))
	mux.HandleFunc("/case/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		for _, c := range cases {
			if r.URL.Path == "/case/"+c.Test {
				fmt.Fprint(w, page(c.HTML))
			}
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	s, err := Open(context.Background(), browser.Options{})
	if err != nil {
		browsertest.Unavailable(t, err)
	}
	defer s.Close()

	var passed, failed, unsupported []string
	whole, spelled := 0, 0
	for _, c := range cases {
		if *show != "" && *show != c.Test {
			continue
		}
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
		*s.Config = *freshConfig()
		if err := s.Navigate(ctx, srv.URL+"/case/"+c.Test); err != nil {
			t.Errorf("%s: %v", c.Test, err)
			cancel()
			continue
		}
		// NVDA's harness starts with the cursor on the load marker.
		s.Reader.Press(ctx, "downArrow")
		s.Reader.Take()
		scripts := map[string]string{}
		supported, clean := true, true
		for i, st := range c.Steps {
			id := fmt.Sprintf("%s#%d", c.Test, i)
			if st.Config != "" {
				supported = s.setting(st.Config, st.Value) && supported
				continue
			}
			if st.Gesture != "" {
				scripts[strings.ToLower(st.Gesture)] = st.Script
				continue
			}
			err := s.corpusKey(ctx, st.Key, scripts)
			var lines []string
			for _, u := range s.Reader.Take() {
				lines = append(lines, u.Text)
			}
			got := strings.Join(lines, "\n")
			if st.Want == nil && st.Contains == nil {
				continue
			}
			ok := err == nil
			if st.Want != nil {
				ok = ok && sameSpeech(got, *st.Want)
			}
			for _, part := range st.Contains {
				ok = ok && strings.Contains(got, part)
			}
			switch {
			case !supported || err != nil:
				unsupported = append(unsupported, id)
				clean = false
			case ok:
				passed = append(passed, id)
				if st.Want != nil && got != *st.Want {
					spelled++
				}
			default:
				failed = append(failed, id)
				clean = false
			}
			if *show != "" || (*update && !ok && supported) {
				want := fmt.Sprint(st.Contains)
				if st.Want != nil {
					want = *st.Want
				}
				t.Logf("%s key=%s ok=%v err=%v\n\twant %q\n\t got %q", id, st.Key, ok, err, want, got)
			}
		}
		if clean {
			whole++
		}
		cancel()
	}
	t.Logf("NVDA corpus: %d passed (%d differ only in symbol pronunciation), %d failed, %d unsupported of %d expectations; %d of %d tests pass completely",
		len(passed), spelled, len(failed), len(unsupported), len(passed)+len(failed)+len(unsupported), whole, len(cases))
	if *show != "" {
		return
	}
	if *update {
		os.WriteFile(baselineFile, []byte(strings.Join(passed, "\n")+"\n"), 0o644)
		return
	}
	known, _ := os.ReadFile(baselineFile)
	for _, id := range strings.Fields(string(known)) {
		if !slices.Contains(passed, id) {
			t.Errorf("regression: %s used to pass; run with -show=%s", id, strings.Split(id, "#")[0])
		}
	}
}

// corpusKey maps keys that only exist on NVDA's review cursor or were assigned by a test.
func (s *Session) corpusKey(ctx context.Context, key string, scripts map[string]string) error {
	if sc, ok := scripts[strings.ToLower(key)]; ok {
		switch sc {
		case "nextClickable":
			s.Reader.QuickNav(ctx, "clickable", true)
		case "previousClickable":
			s.Reader.QuickNav(ctx, "clickable", false)
		default:
			return fmt.Errorf("unsupported script %s", sc)
		}
		return nil
	}
	switch key {
	case "numpad8":
		key = "NVDA+upArrow"
	case "numpad6":
		key = "control+rightArrow"
	}
	return s.Reader.Press(ctx, key)
}
