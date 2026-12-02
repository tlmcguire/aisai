package audit

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tlmcguire/aisai/internal/config"
	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/registry"
)

func TestLocalMavenGraphUsesParentPropertiesAndManagement(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "parent/pom.xml", `<project>
  <groupId>org.example</groupId><artifactId>parent</artifactId><version>1</version>
  <properties><library.version>2.0</library.version><utility.version>3.0</utility.version></properties>
  <dependencyManagement><dependencies>
    <dependency><groupId>org.example</groupId><artifactId>library</artifactId><version>${library.version}</version></dependency>
    <dependency><groupId>org.example</groupId><artifactId>unused</artifactId><version>5.0</version></dependency>
  </dependencies></dependencyManagement>
  <dependencies>
    <dependency><groupId>org.example</groupId><artifactId>utility</artifactId><version>${utility.version}</version></dependency>
  </dependencies>
</project>`)
	writeFile(t, root, "app/pom.xml", `<project>
  <parent><groupId>org.example</groupId><artifactId>parent</artifactId><version>1</version>
    <relativePath>../parent</relativePath></parent>
  <artifactId>app</artifactId>
  <properties><library.version>2.5</library.version><utility.version>3.5</utility.version></properties>
  <dependencies><dependency><groupId>${project.groupId}</groupId><artifactId>library</artifactId></dependency></dependencies>
</project>`)
	manager := NewManager(Deps{Config: &config.Config{Offline: true}})
	project := model.Package{PURL: "pkg:generic/maven-project", Name: "maven-project"}
	packages, _, skipped, resolution := manager.buildProjectGraph(context.Background(), root, project, false)
	if resolution != "manifest" || len(skipped) != 0 {
		t.Fatalf("resolution = %s, skipped = %+v", resolution, skipped)
	}
	want := map[model.PURL]bool{
		"pkg:maven/org.example/library@2.5": true,
		"pkg:maven/org.example/utility@3.0": true,
		"pkg:maven/org.example/utility@3.5": true,
	}
	for _, pkg := range packages[1:] {
		if !want[pkg.PURL] {
			t.Errorf("unexpected package %s", pkg.PURL)
		}
		delete(want, pkg.PURL)
	}
	if len(want) != 0 {
		t.Errorf("missing packages %v", want)
	}
}

func TestLocalMavenParentMustMatchAndStayInCheckout(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "project")
	parent := `<project><groupId>org.example</groupId><artifactId>parent</artifactId><version>1</version>
  <dependencyManagement><dependencies>
    <dependency><groupId>org.example</groupId><artifactId>library</artifactId><version>2.0</version></dependency>
  </dependencies></dependencyManagement></project>`
	writeFile(t, base, "pom.xml", parent)
	writeFile(t, root, "pom.xml", parent)
	dir := filepath.Join(root, "app")
	read := projectMavenDeclarations(context.Background(), root, []string{root, dir}, nil)
	for _, test := range []struct{ name, version, relative, want string }{
		{"default path", "1", "", "2.0"},
		{"mismatched coordinates", "3", "", ""},
		{"disabled", "1", "<relativePath/>", ""},
		{"outside checkout", "1", "<relativePath>../../pom.xml</relativePath>", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			pom := `<project><parent><groupId>org.example</groupId><artifactId>parent</artifactId><version>` + test.version + `</version>` + test.relative + `</parent>
  <artifactId>app</artifactId><dependencies>
    <dependency><groupId>org.example</groupId><artifactId>library</artifactId></dependency>
  </dependencies></project>`
			got := read(dir, pom)
			if len(got) != 1 || got[0].Version != test.want {
				t.Fatalf("read dependencies = %+v, want library version %q", got, test.want)
			}
		})
	}
}

func TestLocalMavenGraphImportsBOMsInOrder(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "platform/pom.xml", `<project>
  <groupId>org.example</groupId><artifactId>platform</artifactId><version>1</version><packaging>pom</packaging>
  <properties><shared.version>2.0</shared.version></properties>
  <dependencyManagement><dependencies>
    <dependency><groupId>org.example</groupId><artifactId>shared</artifactId><version>${shared.version}</version></dependency>
    <dependency><groupId>org.example</groupId><artifactId>nested</artifactId><version>1</version><type>pom</type><scope>import</scope></dependency>
  </dependencies></dependencyManagement>
</project>`)
	writeFile(t, root, "nested/pom.xml", `<project>
  <groupId>org.example</groupId><artifactId>nested</artifactId><version>1</version><packaging>pom</packaging>
  <dependencyManagement><dependencies>
    <dependency><groupId>org.example</groupId><artifactId>utility</artifactId><version>3.0</version></dependency>
    <dependency><groupId>org.example</groupId><artifactId>platform</artifactId><version>1</version><type>pom</type><scope>import</scope></dependency>
  </dependencies></dependencyManagement>
</project>`)
	writeFile(t, root, "later/pom.xml", `<project>
  <groupId>org.example</groupId><artifactId>later</artifactId><version>1</version><packaging>pom</packaging>
  <dependencyManagement><dependencies>
    <dependency><groupId>org.example</groupId><artifactId>shared</artifactId><version>9.0</version></dependency>
    <dependency><groupId>org.example</groupId><artifactId>another</artifactId><version>4.0</version></dependency>
  </dependencies></dependencyManagement>
</project>`)
	writeFile(t, root, "app/pom.xml", `<project>
  <groupId>org.example</groupId><artifactId>app</artifactId><version>1</version>
  <properties><platform.version>1</platform.version><shared.version>8.0</shared.version></properties>
  <dependencyManagement><dependencies>
    <dependency><groupId>org.example</groupId><artifactId>platform</artifactId><version>${platform.version}</version><type>pom</type><scope>import</scope></dependency>
    <dependency><groupId>org.example</groupId><artifactId>later</artifactId><version>1</version><type>pom</type><scope>import</scope></dependency>
    <dependency><groupId>org.example</groupId><artifactId>another</artifactId><version>5.0</version></dependency>
  </dependencies></dependencyManagement>
  <dependencies>
    <dependency><groupId>org.example</groupId><artifactId>shared</artifactId></dependency>
    <dependency><groupId>org.example</groupId><artifactId>utility</artifactId></dependency>
    <dependency><groupId>org.example</groupId><artifactId>another</artifactId></dependency>
  </dependencies>
</project>`)

	manager := NewManager(Deps{Config: &config.Config{Offline: true}})
	project := model.Package{PURL: "pkg:generic/maven-project", Name: "maven-project"}
	packages, _, skipped, _ := manager.buildProjectGraph(context.Background(), root, project, false)
	if len(packages) != 4 || len(skipped) != 0 {
		t.Fatalf("inventory = %+v, skipped = %+v", packages, skipped)
	}
	want := map[model.PURL]bool{
		"pkg:maven/org.example/shared@2.0":  true,
		"pkg:maven/org.example/utility@3.0": true,
		"pkg:maven/org.example/another@5.0": true,
	}
	for _, pkg := range packages[1:] {
		if !want[pkg.PURL] {
			t.Errorf("unexpected package %s", pkg.PURL)
		}
		delete(want, pkg.PURL)
	}
	if len(want) != 0 {
		t.Errorf("missing packages %v", want)
	}
}

func TestMavenOnlineResolutionFetchesVerifiedParentsAndBOMs(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "pom.xml", `<project>
  <parent><groupId>example</groupId><artifactId>parent</artifactId><version>1</version><relativePath/></parent>
  <artifactId>app</artifactId>
  <repositories><repository><id>untrusted</id><url>https://ignored.example.test/</url></repository></repositories>
  <dependencies><dependency><groupId>example</groupId><artifactId>library</artifactId></dependency></dependencies>
</project>`)
	poms := map[string]string{
		"/maven2/example/parent/1/parent-1.pom": `<project>
  <groupId>example</groupId><artifactId>parent</artifactId><version>1</version>
  <dependencyManagement><dependencies>
    <dependency><groupId>example</groupId><artifactId>bom</artifactId><version>1</version><type>pom</type><scope>import</scope></dependency>
  </dependencies></dependencyManagement></project>`,
		"/maven2/example/bom/1/bom-1.pom": `<project>
  <groupId>example</groupId><artifactId>bom</artifactId><version>1</version>
  <dependencyManagement><dependencies>
    <dependency><groupId>example</groupId><artifactId>library</artifactId><version>2</version></dependency>
  </dependencies></dependencyManagement></project>`,
	}
	requests := 0
	reg, err := registry.NewMaven(registry.MavenOptions{Transport: registryFixtureTransport(func(req *http.Request) (*http.Response, error) {
		requests++
		path, checksum := strings.CutSuffix(req.URL.Path, ".sha256")
		body, ok := poms[path]
		if !ok || req.URL.Host != "repo.maven.apache.org" {
			t.Errorf("unexpected request %s", req.URL)
			return nil, fmt.Errorf("unexpected request %s", req.URL)
		}
		if checksum {
			body = fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	root := model.Package{PURL: "pkg:generic/app", Name: "app", Ecosystem: "local"}
	m := NewManager(Deps{Config: &config.Config{Workspace: t.TempDir()}, Registries: registry.NewSet(reg)})
	m.buildProjectGraph(ctx, dir, root, false)
	if requests != 0 {
		t.Fatalf("opening a local folder without opt-in made %d requests", requests)
	}
	packages, _, skipped, _ := m.buildProjectGraph(ctx, dir, root, true)
	if requests != 4 || len(packages) != 2 || packages[1].Version != "2" || len(skipped) != 0 {
		t.Fatalf("got %d requests, packages %+v, skipped %+v", requests, packages, skipped)
	}
}

func TestLocalMavenProfilesMergeDeterministicDefaults(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "parent/pom.xml", `<project>
    <groupId>example</groupId><artifactId>parent</artifactId><version>1</version>
    <profiles><profile><activation><activeByDefault>true</activeByDefault></activation>
      <dependencyManagement><dependencies>
        <dependency><groupId>example</groupId><artifactId>library</artifactId><version>${library.version}</version></dependency>
      </dependencies></dependencyManagement>
      <properties><library.version>1</library.version></properties>
    </profile></profiles>
  </project>`)
	app := filepath.Join(dir, "app")
	const child = `<project>
    <parent><groupId>example</groupId><artifactId>parent</artifactId><version>1</version>
      <relativePath>../parent/pom.xml</relativePath></parent>
    <artifactId>app</artifactId>
    <dependencies><dependency><groupId>example</groupId><artifactId>library</artifactId></dependency></dependencies>
    <profiles>
      <profile><activation><activeByDefault>true</activeByDefault></activation>
        <properties><library.version>2</library.version></properties>
      </profile>
      <profile><activation><activeByDefault>true</activeByDefault></activation>
        <properties><library.version>3</library.version></properties>
        <dependencies><dependency><groupId>example</groupId><artifactId>extra</artifactId><version>4</version></dependency></dependencies>
      </profile>
      <profile><id>manual</id><dependencies>
        <dependency><groupId>example</groupId><artifactId>manual</artifactId><version>5</version></dependency>
      </dependencies></profile>
      CONDITION
    </profiles>
  </project>`
	read := projectMavenDeclarations(context.Background(), dir, []string{filepath.Join(dir, "parent"), app}, nil)
	got := read(app, strings.Replace(child, "CONDITION", "", 1))
	if len(got) != 2 || got[0].Name != "example:library" || got[0].Version != "3" || got[1].Name != "example:extra" {
		t.Fatalf("default profile declarations = %+v", got)
	}
	condition := `<profile><activation><file><exists>${user.home}/profile-marker</exists></file></activation></profile>`
	got = read(app, strings.Replace(child, "CONDITION", condition, 1))
	if len(got) != 1 || got[0].Name != "example:library" || got[0].Version != "1" {
		t.Fatalf("conditionally activated model declarations = %+v", got)
	}
}

func TestLocalMavenGraphUsesProjectProfileFlags(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, ".mvn/maven.config", "# project profiles\n--activate-profiles\n?release,manual\n-P=-manual\n-Dnote=do not treat -Pignored as a flag\n")
	writeFile(t, root, "pom.xml", `<project>
  <groupId>example</groupId><artifactId>app</artifactId><version>1</version>
  <profiles>
    <profile><id>default</id><activation><activeByDefault>true</activeByDefault></activation>
      <dependencies><dependency><groupId>example</groupId><artifactId>default</artifactId><version>1</version></dependency></dependencies>
    </profile>
    <profile><id>release</id><activation><jdk>17</jdk></activation>
      <dependencies><dependency><groupId>example</groupId><artifactId>release</artifactId><version>2</version></dependency></dependencies>
    </profile>
    <profile><id>manual</id>
      <dependencies><dependency><groupId>example</groupId><artifactId>manual</artifactId><version>3</version></dependency></dependencies>
    </profile>
    <profile><id>ignored</id>
      <dependencies><dependency><groupId>example</groupId><artifactId>ignored</artifactId><version>4</version></dependency></dependencies>
    </profile>
  </profiles>
</project>`)
	m := NewManager(Deps{Config: &config.Config{Workspace: t.TempDir(), Offline: true}})
	project := model.Package{PURL: "pkg:generic/app", Name: "app"}
	packages, _, skipped, _ := m.buildProjectGraph(context.Background(), root, project, false)
	if len(packages) != 2 || packages[1].PURL != "pkg:maven/example/release@2" || len(skipped) != 0 {
		t.Fatalf("profile-resolved inventory = %+v, skipped = %+v", packages, skipped)
	}
}
