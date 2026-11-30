package reach

import (
	"context"
	"fmt"
	"go/parser"
	"go/token"
	"strconv"
	"strings"

	sourceast "github.com/tlmcguire/aisai/internal/ast"
	"github.com/tlmcguire/aisai/internal/model"
)

type importSite struct {
	path string
	line int
}

// ClassifySourceImports records static import evidence from the audited root
// for each dependency, independently of advisory symbol or call evidence.
func ClassifySourceImports(ctx context.Context, files []SourceFile, packages []model.Package, root model.PURL,
	direct map[model.PURL]bool, incomplete bool,
) map[model.PURL]*model.SourceImport {
	groups := make(map[string]map[string][]model.PURL)
	for _, pkg := range packages {
		if pkg.PURL == root {
			continue
		}
		eco := importEcosystem(pkg.Ecosystem)
		if groups[eco] == nil {
			groups[eco] = make(map[string][]model.PURL)
		}
		name := importKey(eco, pkg.Name)
		groups[eco][name] = append(groups[eco][name], pkg.PURL)
	}

	sites := make(map[model.PURL]importSite)
	covered := make(map[string]bool)
	uncertain := make(map[string]bool)
	for _, file := range files {
		if ctx.Err() != nil {
			break
		}
		eco := importLanguage(file.Language)
		if eco == "" || len(groups[eco]) == 0 {
			continue
		}
		covered[eco] = true
		complete := collectSourceImports(ctx, file, func(name string, line int) {
			match := matchingImport(eco, name, groups[eco])
			if len(match) == 1 && sites[match[0]].path == "" {
				sites[match[0]] = importSite{file.Path, line}
			}
		})
		uncertain[eco] = uncertain[eco] || !complete
	}

	result := make(map[model.PURL]*model.SourceImport)
	for _, pkg := range packages {
		if pkg.PURL == root {
			continue
		}
		eco := importEcosystem(pkg.Ecosystem)
		evidence := &model.SourceImport{Status: "unknown"}
		switch {
		case root == "" || len(files) == 0:
			evidence.Reason = "audited root source is unavailable"
		case eco == "":
			evidence.Reason = "source imports for this ecosystem are unsupported"
		case len(groups[eco][importKey(eco, pkg.Name)]) > 1:
			evidence.Reason = "the import name could match multiple graph nodes"
		case sites[pkg.PURL].path != "":
			site := sites[pkg.PURL]
			action := "Static import recorded"
			if eco == "pypi" || eco == "cargo" {
				action = "Static import name matches the dependency name"
			}
			evidence.Status = "imported"
			evidence.Reason = fmt.Sprintf("%s at %s:%d", action, site.path, site.line)
		case ctx.Err() != nil:
			evidence.Reason = "analysis time budget exceeded"
		case incomplete || uncertain[eco]:
			evidence.Reason = "source coverage is incomplete or uses dynamic imports"
		case !covered[eco]:
			evidence.Reason = "no source files for this ecosystem were inspected"
		case !direct[pkg.PURL]:
			evidence.Reason = "the audited root does not show how a transitive dependency is used"
		case eco == "pypi" || eco == "cargo":
			evidence.Reason = "the distribution or crate may use a different import name"
		default:
			evidence.Status = "not-imported"
			evidence.Reason = "no static import was found in the inspected root source"
		}
		result[pkg.PURL] = evidence
	}
	return result
}

func importEcosystem(eco string) string {
	switch strings.ToLower(strings.TrimSpace(eco)) {
	case "pypi", "npm", "cargo":
		return strings.ToLower(strings.TrimSpace(eco))
	case "go", "golang":
		return "go"
	default:
		return ""
	}
}

func importLanguage(lang string) string {
	switch lang {
	case "go":
		return "go"
	case "python":
		return "pypi"
	case "javascript", "typescript":
		return "npm"
	case "rust":
		return "cargo"
	default:
		return ""
	}
}

func importKey(eco, name string) string {
	switch eco {
	case "pypi":
		return strings.ToLower(strings.Join(strings.FieldsFunc(name, func(r rune) bool {
			return r == '-' || r == '_' || r == '.'
		}), "-"))
	case "cargo":
		return strings.ReplaceAll(name, "-", "_")
	default:
		return name
	}
}

func matchingImport(eco, name string, packages map[string][]model.PURL) []model.PURL {
	switch eco {
	case "go":
		for name != "" {
			if matches := packages[name]; len(matches) > 0 {
				return matches
			}
			slash := strings.LastIndexByte(name, '/')
			if slash < 0 {
				break
			}
			name = name[:slash]
		}
		return nil
	case "npm":
		if strings.HasPrefix(name, "@") {
			scope, rest, ok := strings.Cut(name, "/")
			if !ok {
				return nil
			}
			pkg, _, _ := strings.Cut(rest, "/")
			name = scope + "/" + pkg
		} else {
			name, _, _ = strings.Cut(name, "/")
		}
	case "pypi":
		name, _, _ = strings.Cut(name, ".")
	case "cargo":
		name, _, _ = strings.Cut(name, "::")
		name = strings.TrimSpace(name)
		if name == "crate" || name == "self" || name == "super" {
			return nil
		}
	}
	return packages[importKey(eco, name)]
}

func collectSourceImports(ctx context.Context, source SourceFile, record func(string, int)) bool {
	if source.Language == "go" {
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, source.Path, source.Content, parser.ImportsOnly)
		if err != nil {
			return false
		}
		for _, spec := range parsed.Imports {
			if path, err := strconv.Unquote(spec.Path.Value); err == nil {
				record(path, fset.Position(spec.Pos()).Line)
			}
		}
		// plugin.Open can introduce imports unavailable in the source audit.
		return !strings.Contains(source.Content, "plugin.Open")
	}
	return collectScriptImports(ctx, source, record)
}

func collectScriptImports(ctx context.Context, source SourceFile, record func(string, int)) bool {
	parsed, err := sourceast.ParseString(source.Path, source.Content)
	if err != nil {
		return false
	}
	lang := parsed.LanguageDef()
	js := source.Language == "javascript" || source.Language == "typescript"
	complete := !js || !jsDynamicRe.MatchString(source.Content)
	var walk func(sourceast.Node)
	walk = func(node sourceast.Node) {
		if ctx.Err() != nil {
			return
		}
		if lang.IsImport(node.Kind) {
			for _, name := range lang.Imports(node) {
				record(name, node.StartLine)
			}
		}
		if source.Language == "rust" && node.Kind == "extern_crate_declaration" {
			if name, ok := node.Child("name"); ok {
				record(name.Text, node.StartLine)
			}
		}
		if js {
			if module, ok := node.Child("source"); node.Kind == "export_statement" && ok && module.Kind == "string" {
				record(strings.Trim(module.Text, "\"'"), node.StartLine)
			}
			if fn, ok := node.Child("function"); node.Kind == "call_expression" && ok && (fn.Text == "require" || fn.Text == "import") {
				if args, ok := node.Child("arguments"); ok && len(args.Children) > 0 && args.Children[0].Kind == "string" {
					record(strings.Trim(args.Children[0].Text, "\"'"), node.StartLine)
				} else {
					complete = false
				}
			}
		}
		for _, child := range node.Children {
			walk(child)
		}
	}
	walk(parsed.Root())
	return complete && ctx.Err() == nil
}
