package findings

import (
	"strings"
	"testing"

	"github.com/tlmcguire/aisai/internal/model"
)

func TestAdvisoryAndPackageSignalRemainDistinctInExports(t *testing.T) {
	records := []model.Advisory{
		{ID: "CVE-fixture", Package: "pkg:pypi/test@1", Severity: model.SeverityHigh,
			Reach: &model.AdvisoryReach{Status: "reachable", CallPath: []string{"entry.py:10"}}},
		{ID: "SIGNAL-fixture", Package: "pkg:pypi/test@1", Kind: "malicious",
			Evidence: []model.AdvisoryEvidence{{File: "setup.py", Line: 7, Note: "Fixture evidence"}}},
	}
	report, err := WriteHTMLReport(nil, ReportOptions{Advisories: records, AdvisoriesChecked: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"1 known vulnerability", "Malicious-package signals", "entry.py:10", "setup.py:7", "Fixture evidence"} {
		if !strings.Contains(string(report), want) {
			t.Errorf("HTML missing %q", want)
		}
	}
	sarif, err := WriteSARIF(nil, SARIFOptions{Advisories: records})
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateSARIF(sarif); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"advisory:CVE-fixture", "signal:SIGNAL-fixture", "reachable", "entry.py:10", "Fixture evidence"} {
		if !strings.Contains(string(sarif), want) {
			t.Errorf("SARIF missing %q", want)
		}
	}
}
