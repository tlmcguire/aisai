package malicious

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRegistryInstallHooksIdentifyDeclarations(t *testing.T) {
	for _, tc := range []struct {
		ecosystem, file, fixture, rule string
		line                           int
	}{
		{"gem", "sample.gemspec", "Gem::Specification.new do |spec|\n  spec.extensions = ['ext/foo/extconf.rb']\nend", "GEM-EXTENSION", 2},
		{"nuget", "tools/install.ps1", "# legacy project setup", "NUGET-INSTALL", 1},
		{"maven", "pom.xml", "<project xmlns=\"http://maven.apache.org/POM/4.0.0\"><build><plugins><plugin><executions><execution>\n<phase>compile</phase>\n</execution></executions></plugin></plugins></build></project>", "MAVEN-EXECUTION", 2},
		{"composer", "composer.json", "{\n  \"extra\": {\"type\": \"library\"},\n  \"type\": \"composer-plugin\"\n}", "COMPOSER-PLUGIN", 3},
		{"gem", "sample.gemspec", "# spec.extensions = ['example.rb']", "", 0},
		{"nuget", "tests/install.ps1", "# not a NuGet hook", "", 0},
		{"maven", "pom.xml", "<project><build><pluginManagement><plugins><plugin><executions><execution><phase>install</phase></execution></executions></plugin></plugins></pluginManagement></build></project>", "", 0},
		{"maven", "pom.xml", "<project><build><plugins><plugin><executions><execution><phase>deploy</phase></execution></executions></plugin></plugins></build></project>", "", 0},
		{"composer", "composer.json", `{"type":"library","extra":{"type":"composer-plugin"}}`, "", 0},
	} {
		t.Run(tc.ecosystem+"/"+tc.rule, func(t *testing.T) {
			root := t.TempDir()
			file := filepath.Join(root, filepath.FromSlash(tc.file))
			if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte(tc.fixture), 0o600); err != nil {
				t.Fatal(err)
			}
			got := ScanInstallHooks(root, tc.ecosystem)
			if tc.rule == "" && len(got) == 0 {
				return
			}
			if len(got) != 1 || got[0].Rule != "AISAI-MAL-"+tc.rule || got[0].FalsePositiveNote == "" {
				t.Fatalf("unexpected signals: %+v", got)
			}
			if evidence := got[0].Evidence; len(evidence) != 1 || evidence[0].File != tc.file || evidence[0].Line != tc.line || evidence[0].Note == "" {
				t.Fatalf("unexpected evidence: %+v", evidence)
			}
		})
	}
}
