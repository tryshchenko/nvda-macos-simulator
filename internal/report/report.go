// Package report writes audit results for people and for CI.
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"nvda-web/internal/audit"
)

// Write renders a report as "text", "json" or "sarif".
func Write(w io.Writer, format string, r *audit.Report) error {
	switch format {
	case "text", "":
		return text(w, r)
	case "json":
		return encode(w, r)
	case "sarif":
		return encode(w, sarif(r))
	}
	return fmt.Errorf("unknown format %q; use text, json or sarif", format)
}

func encode(w io.Writer, v any) error {
	e := json.NewEncoder(w)
	e.SetIndent("", "  ")
	e.SetEscapeHTML(false)
	return e.Encode(v)
}

func text(w io.Writer, r *audit.Report) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n%s\n\n", r.Title, r.URL)
	fmt.Fprintf(&b, "%d confirmed, %d suspected, %d for manual review, %d unsupported. Checks: %s\n",
		r.Summary[audit.Confirmed], r.Summary[audit.Suspected], r.Summary[audit.Manual], r.Summary[audit.Unsupported], strings.Join(r.Checks, ", "))
	for i, f := range r.Findings {
		fmt.Fprintf(&b, "\n%d. [%s, %s] %s\n", i+1, f.Status, f.Severity, f.Title)
		if len(f.WCAG) > 0 {
			fmt.Fprintf(&b, "   WCAG:     %s\n", strings.Join(f.WCAG, "; "))
		}
		if e := f.Element; e != nil {
			fmt.Fprintf(&b, "   Element:  %s\n", strings.TrimSpace(e.Path+"  "+e.HTML))
		}
		fmt.Fprintf(&b, "   Expected: %s\n   Observed: %s\n   Steps:    %s\n", f.Expected, f.Observed, strings.Join(f.Steps, "; "))
	}
	if len(r.Findings) == 0 {
		b.WriteString("\nNothing found. Automated checks cover only part of WCAG, so this is not a conformance claim.\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

type object = map[string]any

func sarif(r *audit.Report) object {
	level := map[audit.Severity]string{audit.Critical: "error", audit.Serious: "error", audit.Moderate: "warning", audit.Minor: "note"}
	index := map[string]int{}
	rules, results := []object{}, []object{}
	for _, f := range r.Findings {
		if _, ok := index[f.Rule]; !ok {
			index[f.Rule] = len(rules)
			rules = append(rules, object{"id": f.Rule, "shortDescription": object{"text": f.Title}, "help": object{"text": f.Expected},
				"properties": object{"tags": append([]string{"accessibility"}, f.WCAG...)}})
		}
		l := level[f.Severity]
		kind := "fail"
		if f.Status != audit.Confirmed {
			// Only confirmed findings may fail a build. SARIF requires level none otherwise.
			kind, l = "review", "none"
		}
		loc := object{"physicalLocation": object{"artifactLocation": object{"uri": f.URL}}}
		finger := f.Rule
		if f.Element != nil {
			loc["logicalLocations"] = []object{{"fullyQualifiedName": f.Element.Path, "kind": "element"}}
			finger += "|" + f.Element.Path
		}
		results = append(results, object{
			"ruleId": f.Rule, "ruleIndex": index[f.Rule], "level": l, "kind": kind,
			"message":             object{"text": fmt.Sprintf("%s. Expected: %s. Observed: %s. Steps: %s.", f.Title, f.Expected, f.Observed, strings.Join(f.Steps, "; "))},
			"locations":           []object{loc},
			"partialFingerprints": object{"ruleAndElement/v1": finger},
			"properties":          object{"status": f.Status, "severity": f.Severity, "confidence": f.Confidence, "wcag": f.WCAG, "source": f.Source},
		})
	}
	return object{
		"$schema": "https://json.schemastore.org/sarif-2.1.0.json", "version": "2.1.0",
		"runs": []object{{"tool": object{"driver": object{"name": "nvda-web", "rules": rules}}, "results": results}},
	}
}
