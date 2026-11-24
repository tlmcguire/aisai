// Package reach implements W11 dependency reachability analysis across three
// progressively deeper levels (decision D14):
//
//   - Level 1 (import): does the project import the vulnerable package at all?
//     Classifies as "imported" | "not-imported" | "unknown".
//   - Level 2 (symbol): when the advisory names affected symbols/functions,
//     does the project reference any of them?
//     Classifies as "referenced" | "not-referenced" | "unknown".
//   - Level 3 (call): for Go (via go/ast) and Python/JS/TS (via source call
//     graph), does an entry point reach a vulnerable symbol through a chain of
//     calls? Classifies as "reachable" | "unreachable" | "unknown" and records
//     the shortest file:line CallPath.
//
// Soundness rule: a false "unreachable" is worse than a missed finding. Any
// dynamic import, reflection, eval/getattr, or budget exhaustion yields
// "unknown" with an explicit Reason, never "unreachable".
package reach

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/tlmcguire/aisai/internal/model"
)

// Options bounds reachability work per audit so large repositories finish
// predictably and report partial results honestly.
type Options struct {
	// MaxDuration bounds total analysis time. Zero defaults to 5 seconds.
	MaxDuration time.Duration
	// MaxFiles bounds how many source files are inspected. Zero defaults to 2000.
	MaxFiles int
}

// SourceFile is one source file in the audited project.
type SourceFile struct {
	Path     string // workspace-relative slash path
	Language string // "go", "python", "javascript", "typescript", "rust"
	Content  string
}

// LoadProjectFiles reads supported source files from dir up to opts.MaxFiles.
// Returns the files and whether the file cap was hit.
func LoadProjectFiles(dir string, opts Options) ([]SourceFile, bool, error) {
	maxFiles := opts.MaxFiles
	if maxFiles <= 0 {
		maxFiles = 2000
	}
	var out []SourceFile
	truncated := false
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" || name == "target" || name == "__pycache__" {
				return filepath.SkipDir
			}
			return nil
		}
		lang := langForExt(filepath.Ext(name))
		if lang == "" {
			return nil
		}
		if len(out) >= maxFiles {
			truncated = true
			return filepath.SkipAll
		}
		data, rerr := os.ReadFile(p)
		if rerr != nil || len(data) > 2<<20 {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		out = append(out, SourceFile{
			Path:     filepath.ToSlash(rel),
			Language: lang,
			Content:  string(data),
		})
		return nil
	})
	return out, truncated, err
}

func langForExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".go":
		return "go"
	case ".py":
		return "python"
	case ".js", ".mjs", ".cjs", ".jsx":
		return "javascript"
	case ".ts", ".mts", ".cts", ".tsx":
		return "typescript"
	case ".rs":
		return "rust"
	default:
		return ""
	}
}

// Analyze classifies reachability for one advisory against the audited project's
// source files.
func Analyze(files []SourceFile, pkg model.Package, adv model.Advisory, opts Options) *model.AdvisoryReach {
	budget := opts.MaxDuration
	if budget <= 0 {
		budget = 5 * time.Second
	}
	deadline := time.Now().Add(budget)

	if len(files) == 0 {
		return &model.AdvisoryReach{
			Level:  "import",
			Status: "unknown",
			Reason: "no parsed source files available for reachability analysis",
		}
	}

	// Check for dynamic loading / reflection patterns that prevent proving unreachability.
	if dynReason := detectDynamicUse(files, pkg); dynReason != "" {
		return &model.AdvisoryReach{
			Level:  "import",
			Status: "unknown",
			Reason: dynReason,
		}
	}

	// Go call-graph level (Level 3) when Go files and symbols are present.
	if isGoEcosystem(pkg.Ecosystem) && hasLang(files, "go") && len(adv.Symbols) > 0 {
		return analyzeGoCallGraph(files, pkg, adv.Symbols, deadline)
	}

	// Level 1: import-level check for PyPI, npm, crates.io, Go.
	imported := false
	for _, f := range files {
		if time.Now().After(deadline) {
			return &model.AdvisoryReach{
				Level:  "import",
				Status: "unknown",
				Reason: "analysis time budget exceeded",
			}
		}
		if fileImportsPackage(f, pkg) {
			imported = true
			break
		}
	}
	if !imported {
		return &model.AdvisoryReach{
			Level:  "import",
			Status: "not-imported",
			Reason: fmt.Sprintf("package %s is not imported by any audited source file", pkg.Name),
		}
	}

	// If the advisory has no symbol list, Level 1 is the deepest level possible.
	if len(adv.Symbols) == 0 {
		return &model.AdvisoryReach{
			Level:  "import",
			Status: "imported",
			Reason: "package is imported; advisory does not name specific vulnerable symbols",
		}
	}

	// Level 2: symbol-level check.
	referenced, refFile, refLine, refSym := findSymbolReference(files, adv.Symbols, deadline)
	if refFile == "BUDGET" {
		return &model.AdvisoryReach{
			Level:  "symbol",
			Status: "unknown",
			Reason: "analysis time budget exceeded",
		}
	}
	if !referenced {
		return &model.AdvisoryReach{
			Level:  "symbol",
			Status: "not-referenced",
			Reason: fmt.Sprintf("package %s is imported, but none of its vulnerable symbols (%s) are referenced", pkg.Name, strings.Join(shortSymbols(adv.Symbols), ", ")),
		}
	}

	// Level 3 for Python/JS/TS: trace from entry points to the symbol call site.
	if callReach := analyzeScriptCallGraph(files, adv.Symbols, refFile, refLine, refSym, deadline); callReach != nil {
		return callReach
	}

	return &model.AdvisoryReach{
		Level:    "symbol",
		Status:   "referenced",
		CallPath: []string{fmt.Sprintf("%s (%s:%d)", refSym, refFile, refLine)},
	}
}

// VEXState maps an AdvisoryReach classification to a CycloneDX VEX analysis.state.
func VEXState(r *model.AdvisoryReach) string {
	if r == nil {
		return "in_triage"
	}
	switch r.Status {
	case "unreachable", "not-referenced", "not-imported":
		return "not_affected"
	case "reachable":
		// Only a call path from an entry point proves the vulnerable code runs.
		return "exploitable"
	case "referenced", "imported":
		// Naming or importing the package does not show the vulnerable code runs.
		return "in_triage"
	default:
		return "in_triage"
	}
}

func isGoEcosystem(eco string) bool {
	e := strings.ToLower(eco)
	return e == "go" || e == "golang"
}

func hasLang(files []SourceFile, lang string) bool {
	for _, f := range files {
		if f.Language == lang {
			return true
		}
	}
	return false
}

var (
	pyDynamicRe = regexp.MustCompile(`\b(getattr|__import__|importlib\.import_module|eval|exec)\s*\(`)
	jsDynamicRe = regexp.MustCompile(`\b(eval|new\s+Function)\s*\(|require\s*\(\s*[^'"\s]`)
	goReflectRe = regexp.MustCompile(`"reflect"|\breflect\.ValueOf\b`)
)

func detectDynamicUse(files []SourceFile, pkg model.Package) string {
	for _, f := range files {
		switch f.Language {
		case "python":
			if m := pyDynamicRe.FindStringSubmatch(f.Content); m != nil {
				return fmt.Sprintf("dynamic call (%s) in %s prevents proving unreachability", m[1], f.Path)
			}
		case "javascript", "typescript":
			if jsDynamicRe.MatchString(f.Content) {
				return fmt.Sprintf("dynamic import or eval in %s prevents proving unreachability", f.Path)
			}
		case "go":
			if isGoEcosystem(pkg.Ecosystem) && goReflectRe.MatchString(f.Content) {
				return fmt.Sprintf("reflection in %s prevents proving unreachability", f.Path)
			}
		}
	}
	return ""
}

func fileImportsPackage(f SourceFile, pkg model.Package) bool {
	name := strings.TrimSpace(pkg.Name)
	if name == "" {
		return false
	}
	switch f.Language {
	case "python":
		// PyPI package names normalize "-" to "_" in Python import statements.
		mod := strings.ToLower(strings.ReplaceAll(name, "-", "_"))
		re := regexp.MustCompile(`(?m)^\s*(?:import|from)\s+` + regexp.QuoteMeta(mod) + `\b`)
		return re.MatchString(strings.ToLower(f.Content))
	case "javascript", "typescript":
		re := regexp.MustCompile(`(?:from\s+|require\s*\(\s*|import\s*\(\s*)['"]` + regexp.QuoteMeta(name) + `(?:/[^'"]*)?['"]`)
		return re.MatchString(f.Content)
	case "rust":
		crate := strings.ReplaceAll(name, "-", "_")
		re := regexp.MustCompile(`(?m)^\s*(?:use|extern\s+crate)\s+` + regexp.QuoteMeta(crate) + `\b`)
		return re.MatchString(f.Content)
	case "go":
		return strings.Contains(f.Content, `"`+name+`"`) || strings.Contains(f.Content, `"`+name+`/`)
	default:
		return false
	}
}

func shortSymbol(sym string) string {
	if i := strings.LastIndexAny(sym, "./:"); i >= 0 {
		return sym[i+1:]
	}
	return sym
}

func vulnTargetShorts(symbols []string) map[string]bool {
	out := make(map[string]bool, len(symbols))
	for _, s := range symbols {
		out[shortSymbol(s)] = true
	}
	return out
}

func shortSymbols(syms []string) []string {
	out := make([]string, 0, len(syms))
	for _, s := range syms {
		out = append(out, shortSymbol(s))
	}
	return out
}

func findSymbolReference(files []SourceFile, symbols []string, deadline time.Time) (bool, string, int, string) {
	for _, f := range files {
		if time.Now().After(deadline) {
			return false, "BUDGET", 0, ""
		}
		lines := strings.Split(f.Content, "\n")
		for _, sym := range symbols {
			short := shortSymbol(sym)
			if short == "" {
				continue
			}
			re := regexp.MustCompile(`\b` + regexp.QuoteMeta(short) + `\b`)
			for idx, line := range lines {
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") {
					continue
				}
				if re.MatchString(line) {
					return true, f.Path, idx + 1, sym
				}
			}
		}
	}
	return false, "", 0, ""
}

/* ----------------------------------------------------- Level 3: Go AST */

type callEdge struct {
	target string
	site   string // "file:line"
}

func analyzeGoCallGraph(files []SourceFile, pkg model.Package, symbols []string, deadline time.Time) *model.AdvisoryReach {
	fset := token.NewFileSet()

	// Map each function name -> outgoing calls (local funcs or pkg.Symbol).
	graph := map[string][]callEdge{}
	entries := map[string]string{} // funcName -> "file:line"
	vulnTargets := map[string]bool{}
	for _, s := range symbols {
		vulnTargets[s] = true
		vulnTargets[shortSymbol(s)] = true
	}

	importedPkg := false
	// A blank or dot import runs the package's init code without naming any of
	// its symbols, so a missing path proves nothing: that case stays unknown.
	implicitImport := false
	for _, f := range files {
		if f.Language != "go" {
			continue
		}
		if time.Now().After(deadline) {
			return &model.AdvisoryReach{Level: "call", Status: "unknown", Reason: "analysis time budget exceeded"}
		}
		parsed, err := parser.ParseFile(fset, f.Path, f.Content, 0)
		if err != nil {
			return &model.AdvisoryReach{
				Level:  "call",
				Status: "unknown",
				Reason: fmt.Sprintf("failed to parse %s: %v", f.Path, err),
			}
		}

		// Map local import alias -> full import path.
		importAlias := map[string]string{}
		for _, imp := range parsed.Imports {
			impPath := strings.Trim(imp.Path.Value, `"`)
			if impPath == pkg.Name || strings.HasPrefix(impPath, pkg.Name+"/") {
				importedPkg = true
				if imp.Name != nil && (imp.Name.Name == "_" || imp.Name.Name == ".") {
					implicitImport = true
				}
			}
			alias := filepath.Base(impPath)
			if imp.Name != nil && imp.Name.Name != "" && imp.Name.Name != "." && imp.Name.Name != "_" {
				alias = imp.Name.Name
			}
			importAlias[alias] = impPath
		}

		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			fnName := fn.Name.Name
			pos := fset.Position(fn.Pos())
			if fnName == "main" || fnName == "init" || ast.IsExported(fnName) {
				entries[fnName] = fmt.Sprintf("%s:%d", f.Path, pos.Line)
			}

			recordRefs(fn.Body, fnName, f.Path, fset, importAlias, graph)
		}

		// Package-level variable initialisers run at init time, so they are
		// entry points of their own. Their calls and references count.
		for _, decl := range parsed.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.VAR {
				continue
			}
			entries["<init>"] = fmt.Sprintf("%s:%d", f.Path, fset.Position(gen.Pos()).Line)
			for _, spec := range gen.Specs {
				if vs, ok := spec.(*ast.ValueSpec); ok {
					for _, val := range vs.Values {
						recordRefs(val, "<init>", f.Path, fset, importAlias, graph)
					}
				}
			}
		}
	}

	if implicitImport {
		return &model.AdvisoryReach{
			Level:  "call",
			Status: "unknown",
			Reason: fmt.Sprintf("Go module %s is imported for side effects (blank or dot import); its init code cannot be ruled out", pkg.Name),
		}
	}
	if !importedPkg {
		return &model.AdvisoryReach{
			Level:  "call",
			Status: "unreachable",
			Reason: fmt.Sprintf("Go module %s is not imported by any audited Go file", pkg.Name),
		}
	}

	// BFS from every entry point to any vulnerable symbol.
	entryNames := make([]string, 0, len(entries))
	for name := range entries {
		entryNames = append(entryNames, name)
	}
	sort.Strings(entryNames)

	type step struct {
		node string
		path []string
	}
	var queue []step
	visited := map[string]bool{}
	for _, e := range entryNames {
		visited[e] = true
		queue = append(queue, step{
			node: e,
			path: []string{fmt.Sprintf("%s (%s)", e, entries[e])},
		})
	}

	for len(queue) > 0 {
		if time.Now().After(deadline) {
			return &model.AdvisoryReach{Level: "call", Status: "unknown", Reason: "analysis time budget exceeded"}
		}
		cur := queue[0]
		queue = queue[1:]
		for _, edge := range graph[cur.node] {
			nextPath := append(append([]string(nil), cur.path...), fmt.Sprintf("%s (%s)", edge.target, edge.site))
			if vulnTargets[edge.target] || vulnTargets[shortSymbol(edge.target)] {
				return &model.AdvisoryReach{
					Level:    "call",
					Status:   "reachable",
					CallPath: nextPath,
				}
			}
			if !visited[edge.target] {
				visited[edge.target] = true
				queue = append(queue, step{node: edge.target, path: nextPath})
			}
		}
	}

	if file, line := mentionedOutside(files, vulnTargetShorts(symbols), func(l string) bool { return l == "go" }); file != "" {
		return &model.AdvisoryReach{
			Level:  "call",
			Status: "unknown",
			Reason: fmt.Sprintf("the symbol is named in %s:%d, which the Go call graph does not cover", file, line),
		}
	}
	return &model.AdvisoryReach{
		Level:  "call",
		Status: "unreachable",
		Reason: fmt.Sprintf("Go call-graph analysis found no path from any entry point to %s", strings.Join(shortSymbols(symbols), ", ")),
	}
}

// recordRefs adds an edge from `from` to every name the subtree references: each
// identifier, and each package-qualified selector resolved to its import path.
// Calls, method calls on values, call results and plain function-value
// references are all covered, so none of them can hide a path. Over-approximating
// edges only ever produces a false "reachable", which is the safe direction.
func recordRefs(root ast.Node, from, path string, fset *token.FileSet, importAlias map[string]string, graph map[string][]callEdge) {
	ast.Inspect(root, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Ident:
			site := fmt.Sprintf("%s:%d", path, fset.Position(x.Pos()).Line)
			graph[from] = append(graph[from], callEdge{target: x.Name, site: site})
		case *ast.SelectorExpr:
			if id, ok := x.X.(*ast.Ident); ok {
				if impPath, isImp := importAlias[id.Name]; isImp {
					site := fmt.Sprintf("%s:%d", path, fset.Position(x.Pos()).Line)
					graph[from] = append(graph[from], callEdge{target: impPath + "." + x.Sel.Name, site: site})
				}
			}
		}
		return true
	})
}

/* ------------------------------------------- Level 3: Python / JS / TS */

var (
	pyDefRe  = regexp.MustCompile(`^def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	jsFuncRe = regexp.MustCompile(`^\s*(?:export\s+)?(?:async\s+)?function\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*\(`)
	// identRe matches every identifier, not only call sites, so a function
	// passed as a value (a callback, a map key, a default argument) is an edge.
	identRe = regexp.MustCompile(`[A-Za-z_$][A-Za-z0-9_$]*`)
)

func isScriptLang(lang string) bool {
	return lang == "python" || lang == "javascript" || lang == "typescript"
}

func isDunder(name string) bool {
	return len(name) > 4 && strings.HasPrefix(name, "__") && strings.HasSuffix(name, "__")
}

// mentionedOutside reports the first file, outside the languages this call
// graph covers, that names one of the symbols. A call graph built from one
// language cannot see a call made from another, so such a mention keeps the
// result at "unknown".
func mentionedOutside(files []SourceFile, shorts map[string]bool, covered func(string) bool) (string, int) {
	for _, f := range files {
		if covered(f.Language) {
			continue
		}
		for idx, line := range strings.Split(f.Content, "\n") {
			for _, id := range identRe.FindAllString(line, -1) {
				if shorts[id] {
					return f.Path, idx + 1
				}
			}
		}
	}
	return "", 0
}

func analyzeScriptCallGraph(files []SourceFile, symbols []string, refFile string, refLine int, refSym string, deadline time.Time) *model.AdvisoryReach {
	graph := map[string][]callEdge{}
	entries := map[string]string{}
	vulnShort := map[string]bool{}
	for _, s := range symbols {
		vulnShort[shortSymbol(s)] = true
	}

	for _, f := range files {
		if !isScriptLang(f.Language) {
			continue
		}
		if time.Now().After(deadline) {
			return &model.AdvisoryReach{Level: "call", Status: "unknown", Reason: "analysis time budget exceeded"}
		}
		lines := strings.Split(f.Content, "\n")
		curFunc := "<module>"
		// Module-level code runs on import, so it is always an entry point.
		entries[curFunc] = fmt.Sprintf("%s:1", f.Path)

		for idx, raw := range lines {
			site := fmt.Sprintf("%s:%d", f.Path, idx+1)
			prev := curFunc
			defines := false
			if f.Language == "python" {
				if m := pyDefRe.FindStringSubmatch(raw); m != nil {
					curFunc = m[1]
					defines = true
					// Private helpers are not entry points; dunder methods are
					// called by the runtime, so they are.
					if !strings.HasPrefix(curFunc, "_") || isDunder(curFunc) {
						entries[curFunc] = site
					}
				} else if raw != "" && raw[0] != ' ' && raw[0] != '\t' && !strings.HasPrefix(strings.TrimSpace(raw), "#") {
					curFunc = "<module>"
				}
			} else {
				if m := jsFuncRe.FindStringSubmatch(raw); m != nil {
					curFunc = m[1]
					defines = true
					if strings.Contains(raw, "export ") || curFunc == "main" {
						entries[curFunc] = site
					}
				} else if raw != "" && raw[0] != ' ' && raw[0] != '\t' && !strings.ContainsRune("})]", rune(raw[0])) {
					// Unindented code outside a tracked function is module code. Without
					// this, top-level code after a non-exported function would be
					// attributed to that function and could hide a path.
					curFunc = "<module>"
				}
			}
			// On a definition line, the names belong to the enclosing scope (default
			// arguments, decorators); the body starts on the following lines.
			from := curFunc
			if defines {
				from = prev
			}
			for _, id := range identRe.FindAllString(raw, -1) {
				// The defined name itself is not a reference from the enclosing scope.
				if id == from || id == curFunc {
					continue
				}
				graph[from] = append(graph[from], callEdge{target: id, site: site})
			}
		}
	}

	type step struct {
		node string
		path []string
	}
	var queue []step
	visited := map[string]bool{}
	for name, loc := range entries {
		visited[name] = true
		queue = append(queue, step{node: name, path: []string{fmt.Sprintf("%s (%s)", name, loc)}})
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, edge := range graph[cur.node] {
			nextPath := append(append([]string(nil), cur.path...), fmt.Sprintf("%s (%s)", edge.target, edge.site))
			if vulnShort[edge.target] {
				return &model.AdvisoryReach{
					Level:    "call",
					Status:   "reachable",
					CallPath: nextPath,
				}
			}
			if !visited[edge.target] {
				visited[edge.target] = true
				queue = append(queue, step{node: edge.target, path: nextPath})
			}
		}
	}

	// No entry point reaches the symbol. That is a claim of unreachability, so
	// it needs the whole picture: a mention in another language stays unknown.
	if file, line := mentionedOutside(files, vulnShort, isScriptLang); file != "" {
		return &model.AdvisoryReach{
			Level:  "call",
			Status: "unknown",
			Reason: fmt.Sprintf("the symbol is named in %s:%d, which the script call graph does not cover", file, line),
		}
	}
	return &model.AdvisoryReach{
		Level:  "call",
		Status: "unreachable",
		Reason: fmt.Sprintf("no entry point of the audited Python/JS/TS code reaches %s", strings.Join(shortSymbols(symbols), ", ")),
	}
}
