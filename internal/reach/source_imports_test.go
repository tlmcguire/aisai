package reach

import (
	"context"
	"strings"
	"testing"

	"github.com/tlmcguire/aisai/internal/model"
)

func TestClassifySourceImportsKeepsEvidenceScoped(t *testing.T) {
	root := model.PURL("pkg:generic/project")
	packages := []model.Package{
		{PURL: root, Name: "project", Ecosystem: "local"},
		{PURL: "pkg:golang/example.com/go@1", Name: "example.com/go", Ecosystem: "golang"},
		{PURL: "pkg:golang/example.com/go/lib@1", Name: "example.com/go/lib", Ecosystem: "golang"},
		{PURL: "pkg:golang/example.com/indirect@1", Name: "example.com/indirect", Ecosystem: "golang"},
		{PURL: "pkg:npm/%40scope/lib@1", Name: "@scope/lib", Ecosystem: "npm"},
		{PURL: "pkg:npm/reexport@1", Name: "reexport", Ecosystem: "npm"},
		{PURL: "pkg:npm/unused@1", Name: "unused", Ecosystem: "npm"},
		{PURL: "pkg:pypi/basic-package@1", Name: "basic-package", Ecosystem: "PyPI"},
		{PURL: "pkg:pypi/duplicated@1", Name: "duplicated", Ecosystem: "pypi"},
		{PURL: "pkg:pypi/duplicated@2", Name: "duplicated", Ecosystem: "pypi"},
		{PURL: "pkg:pypi/different-module@1", Name: "different-module", Ecosystem: "pypi"},
		{PURL: "pkg:cargo/some-crate@1", Name: "some-crate", Ecosystem: "cargo"},
		{PURL: "pkg:maven/com.example/unsupported@1", Name: "com.example:unsupported", Ecosystem: "maven"},
	}
	files := []SourceFile{
		{Path: "main.go", Language: "go", Content: "package project\nimport _ \"example.com/go/lib/sub\"\nconst example = \"example.com/go\""},
		{Path: "index.js", Language: "javascript", Content: "const pkg = require('@scope/lib/sub');\nexport { thing } from 'reexport';\nconst s = 'unused';"},
		{Path: "main.py", Language: "python", Content: "from basic_package.sub import method\nimport duplicated"},
		{Path: "main.rs", Language: "rust", Content: "use some_crate::Thing;"},
	}
	direct := map[model.PURL]bool{}
	for _, pkg := range packages {
		direct[pkg.PURL] = pkg.Name != "example.com/indirect"
	}
	got := ClassifySourceImports(context.Background(), files, packages, root, direct, false)
	if len(got) != len(packages)-1 || got[root] != nil {
		t.Fatalf("expected labels for dependencies only, got %+v", got)
	}
	expected := map[model.PURL]string{
		"pkg:golang/example.com/go@1":         "not-imported",
		"pkg:golang/example.com/go/lib@1":     "imported",
		"pkg:golang/example.com/indirect@1":   "unknown",
		"pkg:npm/%40scope/lib@1":              "imported",
		"pkg:npm/reexport@1":                  "imported",
		"pkg:npm/unused@1":                    "not-imported",
		"pkg:pypi/basic-package@1":            "imported",
		"pkg:pypi/duplicated@1":               "unknown",
		"pkg:pypi/duplicated@2":               "unknown",
		"pkg:pypi/different-module@1":         "unknown",
		"pkg:cargo/some-crate@1":              "imported",
		"pkg:maven/com.example/unsupported@1": "unknown",
	}
	for id, want := range expected {
		if label := got[id]; label == nil || label.Status != want || label.Reason == "" {
			t.Errorf("%s = %+v, want %s with evidence", id, label, want)
		}
	}
	if label := got["pkg:npm/%40scope/lib@1"]; !strings.Contains(label.Reason, "index.js:1") {
		t.Errorf("expected the source location, got %+v", label)
	}
}

func TestClassifySourceImportsHandlesIncompleteOrDynamicSource(t *testing.T) {
	root := model.PURL("pkg:generic/root")
	id := model.PURL("pkg:npm/component@1")
	pkgs := []model.Package{{PURL: id, Name: "component", Ecosystem: "npm"}}
	direct := map[model.PURL]bool{id: true}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, test := range []struct {
		name       string
		ctx        context.Context
		text       string
		incomplete bool
	}{
		{"file limit", context.Background(), "const a = 1;", true},
		{"parse error", context.Background(), "const = ;", false},
		{"dynamic import", context.Background(), "import(variable);", false},
		{"expired budget", ctx, "const a = 1;", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			files := []SourceFile{{Path: "main.js", Language: "javascript", Content: test.text}}
			got := ClassifySourceImports(test.ctx, files, pkgs, root, direct, test.incomplete)[id]
			if got.Status != "unknown" {
				t.Errorf("got %+v", got)
			}
		})
	}
}
