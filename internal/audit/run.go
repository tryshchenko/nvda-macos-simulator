package audit

import (
	"context"
	_ "embed"
	"fmt"
	"slices"
	"strings"

	"nvda-web/internal/ax"
	"nvda-web/internal/browser"
	"nvda-web/internal/engine"
)

// axeSource is axe-core 4.14.1 (MPL-2.0), from the npm release.
//
//go:embed axe/axe.min.js
var axeSource string

// Options selects what Run does.
type Options struct {
	Keyboard bool
	Reflow   bool
	Axe      bool
	MaxTabs  int
}

// Run audits the page that is open in the session.
func Run(ctx context.Context, s *engine.Session, o Options) (*Report, []Stop, error) {
	src := s.Reader.Tree().Source
	r := &Report{URL: src.URL, Title: src.Title, Findings: []Finding{}, Summary: map[Status]int{}}
	r.Checks = append(r.Checks, "static")
	r.Add(Static(s.Reader.Tree())...)
	if o.Reflow {
		r.Checks = append(r.Checks, "reflow")
		fs, err := Reflow(ctx, s)
		if err != nil {
			return r, nil, fmt.Errorf("reflow check: %w", err)
		}
		r.Add(fs...)
	}
	if o.Axe {
		r.Checks = append(r.Checks, "axe-core")
		fs, err := Axe(ctx, s)
		if err != nil {
			return r, nil, fmt.Errorf("axe-core: %w", err)
		}
		r.Add(fs...)
	}
	var stops []Stop
	if o.Keyboard {
		// Last, because using the page can change it.
		r.Checks = append(r.Checks, "keyboard")
		var fs []Finding
		var err error
		stops, fs, err = Keyboard(ctx, s, o.MaxTabs)
		r.Add(fs...)
		if err != nil {
			return r, stops, fmt.Errorf("keyboard check: %w", err)
		}
	}
	r.Sort()
	return r, stops, nil
}

// Reflow checks for two-dimensional scrolling at 320 CSS pixels.
func Reflow(ctx context.Context, s *engine.Session) ([]Finding, error) {
	const width = 320
	w, h := s.Page.Viewport()
	if err := s.Page.SetViewport(ctx, width, 256); err != nil {
		return nil, err
	}
	defer func() {
		_ = s.Page.SetViewport(ctx, w, h)
		_ = s.Page.Settle(ctx)
	}()
	if err := s.Page.Settle(ctx); err != nil {
		return nil, err
	}
	t, err := s.Page.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	if t.Content.W <= width+1 {
		return nil, nil
	}
	var wide []*ax.Element
	var walk func(e *ax.Element)
	walk = func(e *ax.Element) {
		if e.Rendered && e.Tag != "#text" && e.Tag != "html" && e.Tag != "body" && e.Bounds.X+e.Bounds.W > width+1 && e.Bounds.W > 0 {
			wide = append(wide, e)
			return
		}
		for _, c := range e.Children {
			walk(c)
		}
	}
	walk(t.DOM)
	f := Finding{Rule: "reflow", Title: "Page needs horizontal scrolling at 320 pixels", Status: Suspected, Severity: Serious, WCAG: []string{"1.4.10"},
		Expected: "Content fits a 320 pixel wide window, except tables, maps, diagrams and the like",
		Observed: fmt.Sprintf("The content is %.0f pixels wide", t.Content.W),
		Steps:    []string{"Open " + t.URL, "Set the window to 320 by 256 CSS pixels"}}
	if len(wide) > 0 {
		f.Element = elementOf(wide[0], nil)
	}
	return []Finding{f}, nil
}

type axeResult struct{ Violations, Incomplete []axeRule }

type axeRule struct {
	ID, Impact, Help, HelpURL string
	Tags                      []string
	Nodes                     []struct {
		HTML           string
		Target         []any
		FailureSummary string
	}
}

// Axe runs the embedded axe-core in the page.
func Axe(ctx context.Context, s *engine.Session) ([]Finding, error) {
	if _, err := browser.Eval[bool](ctx, s.Page, axeSource+"\n;true"); err != nil {
		return nil, err
	}
	res, err := browser.Eval[axeResult](ctx, s.Page, `axe.run(document, {resultTypes: ['violations', 'incomplete'], iframes: false})`)
	if err != nil {
		return nil, err
	}
	url := s.Reader.Tree().Source.URL
	severity := map[string]Severity{"critical": Critical, "serious": Serious, "moderate": Moderate, "minor": Minor}
	var out []Finding
	for i, group := range [][]axeRule{res.Violations, res.Incomplete} {
		status := []Status{Confirmed, Manual}[i]
		for _, v := range group {
			var crit []string
			best := slices.Contains(v.Tags, "best-practice")
			for _, t := range v.Tags {
				if d, ok := strings.CutPrefix(t, "wcag"); ok && len(d) >= 3 && strings.Trim(d, "0123456789") == "" {
					crit = append(crit, d[:1]+"."+d[1:2]+"."+d[2:])
				}
			}
			st := status
			if best && st == Confirmed {
				st = Suspected
			}
			for _, n := range v.Nodes {
				sev, ok := severity[v.Impact]
				if !ok {
					sev = Minor
				}
				out = append(out, Finding{Rule: "axe/" + v.ID, Title: v.Help, Status: st, Severity: sev, WCAG: crit, Source: "axe-core",
					Element: &Element{Path: fmt.Sprint(n.Target...), HTML: truncate(n.HTML, 240)}, Expected: v.Help,
					Observed: squash(n.FailureSummary), Steps: []string{"Open " + url, "Run axe-core rule " + v.ID + " (" + v.HelpURL + ")"}})
			}
		}
	}
	if len(s.Reader.Tree().Source.Frames) > 1 {
		out = append(out, Finding{Rule: "axe/frames", Title: "axe-core did not check frames", Status: Unsupported, Severity: Minor, Source: "axe-core",
			Expected: "Frames are checked", Observed: "axe-core ran in the top-level document only; the other checks include frames", Steps: []string{"Open " + url}})
	}
	return out, nil
}
