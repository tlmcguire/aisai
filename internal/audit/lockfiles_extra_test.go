package audit

import (
	"context"
	"testing"

	"github.com/tlmcguire/aisai/internal/model"
)

func TestComposerAndNuGetLocksEnumerateNestedDependencies(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "server/composer.json", `{"require":{"php":">=8","demo/app":"1.0.0"}}`)
	writeFile(t, dir, "server/composer.lock", `{"packages":[
	  {"name":"demo/app","version":"1.0.0","require":{"demo/helper":"^2","php":">=8"}},
	  {"name":"demo/helper","version":"2.1.0"}]}`)
	writeFile(t, dir, "desktop/client/packages.lock.json", `{"version":1,"dependencies":{"net8.0":{
	  "Demo.App":{"type":"Direct","resolved":"3.0.0","dependencies":{"demo.helper":"4.0.0"}},
	  "Demo.Helper":{"type":"Transitive","resolved":"4.0.0"},
	  "Local":{"type":"Project","dependencies":{"Demo.Helper":"4.0.0"}}
	}}}`)
	root := model.Package{PURL: "pkg:generic/project", Name: "project"}
	m := NewManager(Deps{})
	pkgs, edges, _, source := m.buildProjectGraph(context.Background(), dir, root, false)
	if len(pkgs) != 5 || source != "lockfile" {
		t.Fatalf("unexpected resolution %q: %+v", source, pkgs)
	}
	want := map[[2]model.PURL]string{
		{root.PURL, "pkg:composer/demo/app@1.0.0"}:                        "composer.json",
		{"pkg:composer/demo/app@1.0.0", "pkg:composer/demo/helper@2.1.0"}: "composer.lock",
		{root.PURL, "pkg:nuget/demo.app@3.0.0"}:                           "packages.lock.json",
		{"pkg:nuget/demo.app@3.0.0", "pkg:nuget/demo.helper@4.0.0"}:       "packages.lock.json",
	}
	for _, edge := range edges {
		key := [2]model.PURL{edge.Source, edge.Target}
		if want[key] != edge.From {
			t.Errorf("unexpected edge %+v", edge)
		}
		delete(want, key)
	}
	if len(want) != 0 {
		t.Errorf("missing edges %+v", want)
	}
}
