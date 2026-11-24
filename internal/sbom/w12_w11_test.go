package sbom

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tlmcguire/aisai/internal/model"
)

// A malicious-package signal stays out of the CycloneDX vulnerability list and
// is written as a component property; a CVE carries its reachability as VEX.
func TestCycloneDXSignalsAndVEX(t *testing.T) {
	pkg := model.Package{PURL: "pkg:npm/evil@1.0.0", Name: "evil", Version: "1.0.0", Ecosystem: "npm", Direct: true}
	cve := model.Advisory{
		ID: "CVE-2026-1", Package: pkg.PURL, Severity: model.SeverityHigh,
		Reach: &model.AdvisoryReach{Level: "call", Status: "reachable", Reason: "entry reaches sink"},
	}
	sig := model.Advisory{
		ID: "AISAI-MAL-INSTALL-HOOK", Package: pkg.PURL, Kind: "malicious", Summary: "postinstall fetches remote code",
		Evidence: []model.AdvisoryEvidence{{File: "package.json", Line: 4}},
	}
	data, err := WriteCycloneDX([]model.Package{pkg}, []model.Advisory{cve, sig}, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Components []struct {
			Advisories []string `json:"advisories"`
			Properties []struct {
				Name  string `json:"name"`
				Value string `json:"value"`
			} `json:"properties"`
		} `json:"components"`
		Vulnerabilities []struct {
			ID       string `json:"id"`
			Analysis *struct {
				State string `json:"state"`
			} `json:"analysis"`
		} `json:"vulnerabilities"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Vulnerabilities) != 1 || doc.Vulnerabilities[0].ID != "CVE-2026-1" {
		t.Fatalf("vulnerabilities = %+v, want only the CVE", doc.Vulnerabilities)
	}
	if a := doc.Vulnerabilities[0].Analysis; a == nil || a.State != "exploitable" {
		t.Errorf("analysis = %+v, want exploitable", a)
	}
	c := doc.Components[0]
	if len(c.Advisories) != 1 || c.Advisories[0] != "CVE-2026-1" {
		t.Errorf("component advisories = %v, want only the CVE", c.Advisories)
	}
	found := false
	for _, p := range c.Properties {
		if p.Name == "aisai:signal:AISAI-MAL-INSTALL-HOOK" && strings.Contains(p.Value, "package.json:4") {
			found = true
		}
	}
	if !found {
		t.Errorf("signal property missing: %+v", c.Properties)
	}
}
