package sbom

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tlmcguire/aisai/internal/findings"
	"github.com/tlmcguire/aisai/internal/model"
)

// TestSchemaFixtures generates examples with the production writers. The CI
// schema job validates the resulting files against the upstream standards.
func TestSchemaFixtures(t *testing.T) {
	dir := os.Getenv("AISAI_SCHEMA_OUTPUT")
	if dir == "" {
		t.Skip("schema output directory is only needed by the external validator")
	}
	components := testPackages()
	advisories := testAdvisories()
	advisories[0].Reach = &model.AdvisoryReach{
		Status: "unreachable", Reason: "No call path from an entry point.",
	}
	cdx, err := WriteCycloneDX(components, advisories, testFindings(), Options{
		AuditID: "schema-check", ToolVersion: "0.8.0", PackageName: components[0].Name, PackageVersion: components[0].Version,
		Edges: []model.GraphEdge{{Source: components[0].PURL, Target: components[1].PURL}},
	})
	if err != nil {
		t.Fatal(err)
	}
	sarif, err := findings.WriteSARIF(testFindings(), findings.SARIFOptions{ToolVersion: "0.8.0", Advisories: advisories})
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"audit.cdx.json": cdx, "audit.sarif": sarif} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
