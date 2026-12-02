package sbom

import (
	"encoding/json"
	"testing"

	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/registry"
)

// A Go module's PURL must reach the CycloneDX export unchanged, with its
// case and its slashes, and the advisory that names it must still join to
// it. The join key is the PURL, so a mangled PURL silently drops advisories.
func TestGoPURLSurvivesCycloneDXExport(t *testing.T) {
	const module = "github.com/Azure/go-autorest/autorest"
	const version = "v0.11.29"
	want := model.PackageURLFor(registry.Go, module, version)
	if want != "pkg:golang/github.com/Azure/go-autorest/autorest@v0.11.29" {
		t.Fatalf("PURL = %s", want)
	}
	pkgs := []model.Package{{PURL: want, Name: module, Version: version, Ecosystem: registry.Go, Direct: true}}
	advs := []model.Advisory{{ID: "GO-2024-0001", Source: "osv", Package: want}}

	raw, err := WriteCycloneDX(pkgs, advs, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Components []struct {
			PURL string `json:"purl"`
		} `json:"components"`
		Vulnerabilities []struct {
			ID      string              `json:"id"`
			Affects []affectedComponent `json:"affects"`
		} `json:"vulnerabilities"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Components) != 1 {
		t.Fatalf("components = %d, want 1", len(doc.Components))
	}
	got := doc.Components[0]
	if got.PURL != string(want) {
		t.Errorf("exported purl = %q, want %q", got.PURL, want)
	}
	if len(doc.Vulnerabilities) != 1 || doc.Vulnerabilities[0].ID != "GO-2024-0001" || len(doc.Vulnerabilities[0].Affects) != 1 || doc.Vulnerabilities[0].Affects[0].Ref != string(want) {
		t.Errorf("advisory join = %+v, want GO-2024-0001 on %s", doc.Vulnerabilities, want)
	}
}
