package sast

import (
	"github.com/tlmcguire/aisai/internal/ast"
)

// InstallNetworkFlow is a possible environment-to-request flow in a Node
// lifecycle script. It records positions without copying source or values.
type InstallNetworkFlow struct {
	SourceLine int
	SinkLine   int
}

// FindNodeInstallNetworkFlows uses the JS taint engine with environment
// sources and outgoing request sinks only. It is scoped to one file.
func FindNodeInstallNetworkFlows(file *ast.File) []InstallNetworkFlow {
	if file == nil || file.Language != "javascript" {
		return nil
	}
	lang := *jsTaint
	lang.params = func(ast.Node) map[string]objectSource { return nil }
	lang.sources = []taintSource{{re(`\bprocess\.env\b`), "an environment variable", true}}
	lang.assigns = nil
	// Escaping and encoding preserve the data for the purposes of this check.
	lang.sanitizers, lang.numeric = nil, nil
	lang.sinks = []taintSink{snk("install-network-flow",
		`^(?:fetch|axios|http\.get|https\.get|http\.request|https\.request)(?:\.(?:get|post|put|delete|patch|request))?$`,
		"an outgoing request")}
	analysis := &analyzer{f: file, lang: &lang, summaries: map[string]*funcSummary{}, ambiguous: map[string]bool{}}
	root := file.Root()
	analysis.collectFunctions(root)
	analysis.summarize()
	analysis.out = nil
	analysis.walkScope(root, analysis.newScopeState(nil), 0)
	var flows []InstallNetworkFlow
	seen := make(map[InstallNetworkFlow]bool)
	for _, finding := range analysis.out {
		flow := InstallNetworkFlow{SourceLine: finding.t.line, SinkLine: finding.line}
		if !seen[flow] {
			flows = append(flows, flow)
			seen[flow] = true
		}
	}
	return flows
}
