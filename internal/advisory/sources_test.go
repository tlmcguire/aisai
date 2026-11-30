package advisory

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tlmcguire/aisai/internal/model"
)

func TestMergeAdvisoriesDeduplicatesByAlias(t *testing.T) {
	osv := []model.Advisory{{
		ID:       "CVE-2026-1234",
		Source:   "osv",
		Sources:  []string{"osv"},
		Aliases:  []string{"GHSA-aaaa-bbbb-cccc"},
		Severity: model.SeverityHigh,
		Summary:  "OSV summary",
	}}
	ghsa := []model.Advisory{{
		ID:       "GHSA-aaaa-bbbb-cccc",
		Source:   "ghsa",
		Sources:  []string{"ghsa"},
		Aliases:  []string{"CVE-2026-1234"},
		Severity: model.SeverityCritical,
		CWE:      []string{"CWE-79"},
		FixedIn:  []string{"2.0.1"},
	}}
	merged := MergeAdvisories(osv, ghsa)
	if len(merged) != 1 {
		t.Fatalf("merged len = %d, want 1", len(merged))
	}
	if merged[0].ID != "CVE-2026-1234" {
		t.Errorf("ID = %q, want CVE-2026-1234", merged[0].ID)
	}
	if len(merged[0].Sources) != 2 || merged[0].Sources[0] != "ghsa" || merged[0].Sources[1] != "osv" {
		t.Errorf("Sources = %v, want [ghsa osv]", merged[0].Sources)
	}
	if merged[0].Severity != model.SeverityCritical {
		t.Errorf("Severity = %q, want critical", merged[0].Severity)
	}
}

func TestAdvisoriesKeepSourceRangesAndPreferTheMostSpecificMatch(t *testing.T) {
	vuln := osvVuln{ID: "CVE-2026-1234", Affected: []osvAffected{
		{Package: osvPackage{Name: "other", Ecosystem: "PyPI"}, Versions: []string{"1.5"}},
		{Package: osvPackage{Name: "demo", Ecosystem: "PyPI"}, Ranges: []osvRange{
			{Type: "ECOSYSTEM", Events: []osvRangeEvent{{Introduced: "0"}, {Fixed: "3"}}},
			{Type: "ECOSYSTEM", Events: []osvRangeEvent{{Introduced: "1"}, {LastAffected: "2"}}},
		}},
	}}
	osv := convertForPackage([]osvVuln{vuln}, "PyPI", "demo", "1.5")
	if len(osv) != 1 || osv[0].Affected == nil || osv[0].Affected.Introduced != "1" ||
		osv[0].Affected.Last != "2" || len(osv[0].Records[0].Ranges) != 2 {
		t.Fatalf("OSV statements = %+v", osv)
	}
	exact := model.AffectedRange{Source: "pypi", Exact: "1.5"}
	merged := MergeAdvisories(osv, []model.Advisory{{
		ID: vuln.ID, Source: "pypi", Affected: &exact,
		Records: []model.AdvisoryRecord{{Source: "pypi", Ranges: []model.AffectedRange{exact}}},
	}})
	if len(merged) != 1 || merged[0].Affected.Exact != "1.5" ||
		len(merged[0].Records) != 2 || len(merged[0].Records[0].Ranges) != 2 {
		t.Fatalf("merged version evidence = %+v", merged)
	}
}

func TestOfflineEPSSKEVWithdrawnAndVEX(t *testing.T) {
	dir := t.TempDir()
	epssFile := filepath.Join(dir, "epss.json")
	kevFile := filepath.Join(dir, "kev.json")

	if err := os.WriteFile(epssFile, []byte(`{"data":[{"cve":"CVE-2026-1234","epss":"0.872","percentile":"0.991","date":"2026-11-20"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kevFile, []byte(`{"dateReleased":"2026-11-21","vulnerabilities":[{"cveID":"CVE-2026-1234","dateAdded":"2026-10-05"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	epss, epssDate, err := LoadEPSSSnapshot(epssFile)
	if err != nil || epssDate != "2026-11-20" {
		t.Fatalf("LoadEPSSSnapshot: err=%v date=%q", err, epssDate)
	}
	kev, kevDate, err := LoadKEVSnapshot(kevFile)
	if err != nil || kevDate != "2026-11-21" {
		t.Fatalf("LoadKEVSnapshot: err=%v date=%q", err, kevDate)
	}

	advs := []model.Advisory{
		{
			ID:       "CVE-2026-1234",
			Source:   "osv",
			Severity: model.SeverityHigh,
			Package:  "pkg:pypi/demo@1.0.0",
			Reach:    &model.AdvisoryReach{Level: "call", Status: "unreachable", Reason: "not called"},
		},
		{
			ID:        "CVE-2026-9999",
			Source:    "osv",
			Severity:  model.SeverityLow,
			Withdrawn: true,
		},
	}
	EnrichRiskSignals(advs, epss, kev)
	if advs[0].EPSS == nil || advs[0].EPSS.Score != 0.872 || advs[0].EPSS.Date != "2026-11-20" {
		t.Fatalf("EPSS = %+v", advs[0].EPSS)
	}
	if advs[0].KEV == nil || advs[0].KEV.ListedOn != "2026-10-05" {
		t.Fatalf("KEV = %+v", advs[0].KEV)
	}

	visible := FilterWithdrawn(advs, false)
	if len(visible) != 1 || visible[0].ID != "CVE-2026-1234" {
		t.Fatalf("FilterWithdrawn(false) = %+v", visible)
	}
	all := FilterWithdrawn(advs, true)
	if len(all) != 2 {
		t.Fatalf("FilterWithdrawn(true) len = %d, want 2", len(all))
	}

	vex := BuildCycloneDX16VEX(advs)
	if vex.SpecVersion != "1.6" || len(vex.Vulnerabilities) != 1 {
		t.Fatalf("vex = %+v", vex)
	}
	if vex.Vulnerabilities[0].Analysis.State != "not_affected" || vex.Vulnerabilities[0].Analysis.Justification != "code_not_reachable" {
		t.Errorf("VEX analysis = %+v", vex.Vulnerabilities[0].Analysis)
	}

	sr := SourceRecord{Name: "epss", LastSynced: time.Now().Add(-48 * time.Hour), MaxAge: 24 * time.Hour}
	if !sr.IsStale(time.Now()) {
		t.Error("expected 48h old source with 24h maxAge to be stale")
	}
}
