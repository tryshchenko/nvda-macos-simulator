package report

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"nvda-web/internal/audit"
)

func sample() *audit.Report {
	r := &audit.Report{URL: "https://example.com/", Title: "T"}
	f := audit.Finding{Rule: "control-name", Title: "Button has no accessible name", Severity: audit.Critical, WCAG: []string{"4.1.2"},
		Expected: "A name", Observed: "None", Steps: []string{"Open it"}, Element: &audit.Element{Path: "main > button"}}
	f.Status = audit.Confirmed
	g := f
	g.Status, g.WCAG = audit.Suspected, nil
	r.Add(f, g)
	return r
}

func TestFormats(t *testing.T) {
	for format, want := range map[string]string{"text": "1 confirmed, 1 suspected", "json": `"4.1.2 Name, Role, Value (A)"`, "sarif": `"version": "2.1.0"`} {
		var b bytes.Buffer
		if err := Write(&b, format, sample()); err != nil || !strings.Contains(b.String(), want) {
			t.Errorf("%s: err=%v, missing %q in %s", format, err, want, b.String())
		}
	}
	if Write(&bytes.Buffer{}, "xml", sample()) == nil {
		t.Error("unknown formats must be an error")
	}
}

// Only confirmed findings may fail a build.
func TestSarifLevels(t *testing.T) {
	var b bytes.Buffer
	Write(&b, "sarif", sample())
	var s struct {
		Runs []struct {
			Results []struct{ Level, Kind string }
		}
	}
	if err := json.Unmarshal(b.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	res := s.Runs[0].Results
	if res[0].Level != "error" || res[0].Kind != "fail" || res[1].Level != "none" || res[1].Kind != "review" {
		t.Errorf("results = %+v", res)
	}
}
