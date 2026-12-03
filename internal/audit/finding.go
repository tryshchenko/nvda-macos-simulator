// Package audit finds accessibility problems, by inspecting pages and by using them
// with the keyboard.
//
// NVDA's presentation rules are not WCAG requirements. A finding names a criterion
// only where the evidence supports it.
package audit

import (
	"fmt"
	"slices"
	"strings"

	"nvda-web/internal/ax"
	"nvda-web/internal/ia2"
)

// Status says how sure a finding is.
type Status string

const (
	// Confirmed findings were observed directly.
	Confirmed Status = "confirmed"
	// Suspected findings are probable, but depend on something a person has to judge.
	Suspected Status = "suspected"
	// Manual marks something that needs a human decision.
	Manual Status = "manual-review"
	// Unsupported checks could not run. They are never counted as passing.
	Unsupported Status = "unsupported"
)

// Severity is the effect on the user.
type Severity string

const (
	Critical Severity = "critical"
	Serious  Severity = "serious"
	Moderate Severity = "moderate"
	Minor    Severity = "minor"
)

// Rank orders severities, worst first.
func (s Severity) Rank() int {
	return slices.Index([]Severity{Critical, Serious, Moderate, Minor}, s)
}

// Element is the evidence for a finding.
type Element struct {
	Ref  string `json:"ref,omitempty"`
	Path string `json:"path,omitempty"`
	HTML string `json:"html,omitempty"`
	Role string `json:"role,omitempty"`
	Name string `json:"name,omitempty"`
}

// Finding is one problem.
type Finding struct {
	Rule       string   `json:"rule"`
	Title      string   `json:"title"`
	Status     Status   `json:"status"`
	Severity   Severity `json:"severity"`
	Confidence string   `json:"confidence"`
	WCAG       []string `json:"wcag,omitempty"`
	URL        string   `json:"url"`
	Element    *Element `json:"element,omitempty"`
	Expected   string   `json:"expected"`
	Observed   string   `json:"observed"`
	Steps      []string `json:"steps"`
	Source     string   `json:"source"`
}

// criteria names the WCAG 2.2 success criteria that rules refer to.
var criteria = map[string]string{
	"1.1.1": "Non-text Content (A)", "1.3.1": "Info and Relationships (A)", "1.4.3": "Contrast (Minimum) (AA)",
	"1.4.4": "Resize Text (AA)", "1.4.10": "Reflow (AA)", "2.1.1": "Keyboard (A)", "2.1.2": "No Keyboard Trap (A)",
	"2.4.1": "Bypass Blocks (A)", "2.4.2": "Page Titled (A)", "2.4.3": "Focus Order (A)", "2.4.4": "Link Purpose (In Context) (A)",
	"2.4.7": "Focus Visible (AA)", "3.1.1": "Language of Page (A)", "3.2.1": "On Focus (A)", "3.3.1": "Error Identification (A)",
	"3.3.2": "Labels or Instructions (A)", "4.1.2": "Name, Role, Value (A)", "4.1.3": "Status Messages (AA)",
}

// Criterion formats a success criterion.
func Criterion(id string) string {
	if n, ok := criteria[id]; ok {
		return id + " " + n
	}
	return id
}

// Ref formats an element reference.
func Ref(id ax.ID) string { return fmt.Sprintf("e%d", id) }

func elementOf(d *ax.Element, a *ia2.Accessible) *Element {
	e := &Element{}
	if d != nil {
		e.Ref, e.Path, e.HTML = Ref(d.ID), d.Path(), d.Snippet()
	}
	if a != nil {
		e.Ref, e.Role, e.Name = Ref(a.ID), a.Role.String(), a.Name
	}
	return e
}

// Report is the result of an audit.
type Report struct {
	URL      string         `json:"url"`
	Title    string         `json:"title"`
	Findings []Finding      `json:"findings"`
	Checks   []string       `json:"checks"`
	Summary  map[Status]int `json:"summary"`
}

// Add appends findings and keeps the summary current.
func (r *Report) Add(fs ...Finding) {
	if r.Summary == nil {
		r.Summary = map[Status]int{}
	}
	for _, f := range fs {
		if f.URL == "" {
			f.URL = r.URL
		}
		if f.Source == "" {
			f.Source = "nvda-web"
		}
		if f.Confidence == "" {
			f.Confidence = map[Status]string{Confirmed: "high", Suspected: "medium", Manual: "low", Unsupported: "none"}[f.Status]
		}
		for i, c := range f.WCAG {
			f.WCAG[i] = Criterion(c)
		}
		r.Findings = append(r.Findings, f)
		r.Summary[f.Status]++
	}
}

// Sort orders findings: confirmed first, then by severity.
func (r *Report) Sort() {
	order := []Status{Confirmed, Suspected, Manual, Unsupported}
	slices.SortStableFunc(r.Findings, func(a, b Finding) int {
		if d := slices.Index(order, a.Status) - slices.Index(order, b.Status); d != 0 {
			return d
		}
		if d := a.Severity.Rank() - b.Severity.Rank(); d != 0 {
			return d
		}
		return strings.Compare(a.Rule, b.Rule)
	})
}

// Worst reports whether a confirmed finding is at least as severe as the limit.
func (r *Report) Worst(limit Severity) bool {
	for _, f := range r.Findings {
		if f.Status == Confirmed && f.Severity.Rank() <= limit.Rank() {
			return true
		}
	}
	return false
}
