package audit

import (
	"context"
	"testing"

	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/registry"
)

func TestBuildProjectGraphReadsBundlerGradleAndMaven(t *testing.T) {
	project := t.TempDir()
	writeFile(t, project, "ruby/Gemfile.lock", `GIT
  remote: https://example.invalid/vendor.git
  revision: abc
  specs:
    CustomGem (1.0.0)
      helper (>= 2.0)

PATH
  remote: extensions
  specs:
    local_ext (1.0.0)
      helper

GEM
  remote: https://rubygems.org/
  specs:
    helper (2.3.0)
    native (3.0.0)
    native (3.0.0-x86_64-linux)
      helper (~> 2.3)

PLATFORMS
  ruby
  x86_64-linux

DEPENDENCIES
  CustomGem!
  local_ext!
  native

BUNDLED WITH
   2.5.0
`)
	writeFile(t, project, "gradle-app/gradle.lockfile", `# generated lock state
org.example:library:4.5.6=compileClasspath,runtimeClasspath
empty=testRuntimeClasspath
`)
	writeFile(t, project, "gradle-old/gradle/dependency-locks/runtimeClasspath.lockfile", "org.legacy:library:2.3.4\n")
	writeFile(t, project, "maven/pom.xml", `<project xmlns="http://maven.apache.org/POM/4.0.0">
  <groupId>org.example</groupId>
  <artifactId>sample</artifactId>
  <version>1</version>
  <properties><managed.version>2.5.0</managed.version></properties>
  <dependencyManagement><dependencies>
    <dependency><groupId>org.Example</groupId><artifactId>Managed</artifactId><version>${managed.version}</version></dependency>
    <dependency><groupId>org.example</groupId><artifactId>unused</artifactId><version>5.0</version></dependency>
  </dependencies></dependencyManagement>
  <dependencies>
    <dependency><groupId>org.Example</groupId><artifactId>Managed</artifactId></dependency>
    <dependency><groupId>${project.groupId}</groupId><artifactId>dynamic</artifactId><version>[1,2)</version></dependency>
    <dependency><groupId>org.example</groupId><artifactId>system</artifactId><version>1</version><scope>system</scope></dependency>
  </dependencies>
</project>`)
	root := model.Package{PURL: "pkg:generic/project", Name: "project"}
	packages, edges, skipped, resolution := NewManager(Deps{}).buildProjectGraph(context.Background(), project, root, false)
	if resolution != "lockfile" || len(packages) != 9 || len(skipped) != 1 || skipped[0].Name != "org.example:dynamic" {
		t.Fatalf("inventory %s has packages %+v and skipped %+v", resolution, packages, skipped)
	}
	components := map[model.PURL]model.Package{}
	for _, pkg := range packages {
		components[pkg.PURL] = pkg
	}
	for _, target := range []struct {
		id     model.PURL
		source string
		direct bool
	}{
		{"pkg:gem/CustomGem@1.0.0", "git", true},
		{"pkg:gem/local_ext@1.0.0", "path", true},
		{"pkg:gem/native@3.0.0", "registry", true},
		{"pkg:gem/helper@2.3.0", "registry", false},
		{"pkg:maven/org.example/library@4.5.6", "registry", false},
		{"pkg:maven/org.legacy/library@2.3.4", "registry", false},
		{"pkg:maven/org.Example/Managed@2.5.0", "", true},
	} {
		got, exists := components[target.id]
		if !exists || got.Source != target.source || got.Direct != target.direct {
			t.Errorf("%s = %+v, want source %q, direct %v", target.id, got, target.source, target.direct)
		}
	}
	wantEdges := map[[2]model.PURL]string{
		{root.PURL, "pkg:gem/CustomGem@1.0.0"}:              "Gemfile",
		{"pkg:gem/CustomGem@1.0.0", "pkg:gem/helper@2.3.0"}: "Gemfile.lock",
		{"pkg:gem/local_ext@1.0.0", "pkg:gem/helper@2.3.0"}: "Gemfile.lock",
		{"pkg:gem/native@3.0.0", "pkg:gem/helper@2.3.0"}:    "Gemfile.lock",
		{root.PURL, "pkg:maven/org.example/library@4.5.6"}:  "gradle.lockfile",
		{root.PURL, "pkg:maven/org.legacy/library@2.3.4"}:   "gradle/dependency-locks/runtimeClasspath.lockfile",
		{root.PURL, "pkg:maven/org.Example/Managed@2.5.0"}:  "pom.xml",
	}
	for _, edge := range edges {
		key := [2]model.PURL{edge.Source, edge.Target}
		if want := wantEdges[key]; want != "" {
			if edge.From != want {
				t.Errorf("edge %v has provenance %q, want %q", key, edge.From, want)
			}
			delete(wantEdges, key)
		}
	}
	if len(wantEdges) != 0 {
		t.Errorf("missing edges: %v", wantEdges)
	}
	if registry.OSVEcosystem("rubygems") != "RubyGems" || registry.OSVEcosystem("maven") != "Maven" {
		t.Fatal("Ruby or JVM dependencies query the wrong advisory ecosystem")
	}
}
