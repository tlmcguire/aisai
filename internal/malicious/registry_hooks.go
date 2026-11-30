package malicious

import (
	"encoding/json"
	"encoding/xml"
	"io"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/tlmcguire/aisai/internal/model"
)

var gemExtension = regexp.MustCompile(`^\s*\w+\.extensions\s*(?:=|\+=|<<)`)

func scanMoreInstallHooks(dir, ecosystem string) []Signal {
	switch ecosystem {
	case "gem", "maven", "nuget", "composer":
	default:
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer root.Close()

	switch ecosystem {
	case "gem":
		var out []Signal
		paths, _ := fs.Glob(root.FS(), "*.gemspec")
		for _, path := range paths {
			for i, line := range strings.Split(readHookManifest(root, path), "\n") {
				if gemExtension.MatchString(line) {
					out = append(out, registryHook("GEM-EXTENSION", path, i+1,
						"Gem specification declares an extension build hook",
						"The extensions field can run a build script during installation.",
						"Native extensions routinely need a compiler. Review the declared build script if it is unexpected."))
					break
				}
			}
		}
		return out
	case "maven":
		return mavenInstallHooks(readHookManifest(root, "pom.xml"))
	case "nuget":
		const path = "tools/install.ps1"
		if info, err := root.Lstat(path); err == nil && info.Mode().IsRegular() {
			return []Signal{registryHook("NUGET-INSTALL", path, 1,
				"NuGet package ships a legacy PowerShell install hook",
				"Legacy packages.config clients can execute tools/install.ps1 during installation.",
				"Older packages may use the script for legitimate project setup. PackageReference does not run this hook.")}
		}
	case "composer":
		const path = "composer.json"
		if line := composerPluginLine(readHookManifest(root, path)); line > 0 {
			return []Signal{registryHook("COMPOSER-PLUGIN", path, line,
				"Composer package declares a plugin that can run during installation",
				`The manifest's type is "composer-plugin".`,
				"Composer plugins commonly extend package management. Activation depends on the project's allow-plugins configuration.")}
		}
	}
	return nil
}

func readHookManifest(root *os.Root, path string) string {
	const limit = 1 << 20
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return ""
	}
	f, err := root.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit {
		return ""
	}
	return string(data)
}

func composerPluginLine(source string) int {
	if !json.Valid([]byte(source)) {
		return 0
	}
	decoder := json.NewDecoder(strings.NewReader(source))
	if token, _ := decoder.Token(); token != json.Delim('{') {
		return 0
	}
	line := 0
	for decoder.More() {
		key, _ := decoder.Token()
		offset := decoder.InputOffset()
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return 0
		}
		if key == "type" {
			var kind string
			line = 0
			if json.Unmarshal(value, &kind) == nil && kind == "composer-plugin" {
				line = strings.Count(source[:offset], "\n") + 1
			}
		}
	}
	return line
}

func mavenInstallHooks(source string) []Signal {
	decoder := xml.NewDecoder(strings.NewReader(source))
	want := []string{"project", "build", "plugins", "plugin", "executions", "execution", "phase"}
	var path []string
	var out []Signal
	for {
		line, _ := decoder.InputPos()
		token, err := decoder.Token()
		if err == io.EOF {
			return out
		}
		if err != nil {
			return nil
		}
		switch element := token.(type) {
		case xml.StartElement:
			path = append(path, element.Name.Local)
			if !slices.Equal(path, want) {
				continue
			}
			var phase string
			if err := decoder.DecodeElement(&phase, &element); err != nil {
				return nil
			}
			path = path[:len(path)-1]
			switch strings.TrimSpace(phase) {
			case "validate", "initialize", "generate-sources", "process-sources",
				"generate-resources", "process-resources", "compile", "process-classes",
				"generate-test-sources", "process-test-sources", "generate-test-resources",
				"process-test-resources", "test-compile", "process-test-classes", "test",
				"prepare-package", "package", "pre-integration-test", "integration-test",
				"post-integration-test", "verify", "install":
				out = append(out, registryHook("MAVEN-EXECUTION", "pom.xml", line,
					"Maven plugin execution is bound to the install lifecycle",
					"The phase listed here is included when a user runs mvn install.",
					"Testing, signing and packaging plugins often use lifecycle phases. Review the goal and plugin origin if unexpected."))
			}
		case xml.EndElement:
			path = path[:len(path)-1]
		}
	}
}

func registryHook(rule, path string, line int, summary, evidence, falsePositive string) Signal {
	return Signal{
		Rule:              "AISAI-MAL-" + rule,
		Severity:          model.SeverityInfo,
		Summary:           summary,
		Evidence:          []model.AdvisoryEvidence{{File: path, Line: line, Note: evidence}},
		FalsePositiveNote: falsePositive,
	}
}
