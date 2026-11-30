package findings

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"testing"

	"github.com/tlmcguire/aisai/internal/model"
)

func TestAuditInventoryRejectsStaleWriters(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "findings.sqlite")
	first, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	second, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })

	initial := Inventory{
		Metadata:   []byte(`{"status":"initial"}`),
		Packages:   []model.Package{{PURL: "pkg:pypi/example@1"}},
		Advisories: []model.Advisory{{ID: "INITIAL"}},
	}
	const id = "audit"
	revision, err := first.SaveInventory(ctx, id, initial)
	if err != nil {
		t.Fatal(err)
	}
	stale, err := second.LoadInventory(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	latest := Inventory{
		Revision: revision, Metadata: []byte(`{"status":"latest"}`),
		Packages:   []model.Package{{PURL: "pkg:pypi/example@2"}},
		Advisories: []model.Advisory{{ID: "LATEST"}},
	}
	revision, err = first.SaveInventory(ctx, id, latest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := second.SaveInventory(ctx, id, stale); !errors.Is(err, ErrInventoryChanged) {
		t.Fatalf("stale write error = %v", err)
	}
	invalid := Inventory{
		Revision: revision, Metadata: []byte(`{"status":"invalid"}`),
		Packages: []model.Package{{Scorecard: &model.ProjectScorecard{OverallScore: math.NaN()}}},
	}
	if _, err := second.SaveInventory(ctx, id, invalid); err == nil {
		t.Fatal("saved a package that could not be serialized")
	}
	got, err := second.LoadInventory(ctx, id)
	if err != nil || got.Revision != revision || string(got.Metadata) != string(latest.Metadata) ||
		len(got.Packages) != 1 || got.Packages[0].PURL != latest.Packages[0].PURL ||
		len(got.Advisories) != 1 || got.Advisories[0].ID != latest.Advisories[0].ID {
		t.Fatalf("loaded %+v, %v; want %+v at revision %d", got, err, latest, revision)
	}
}
