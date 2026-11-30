package malicious

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/tlmcguire/aisai/internal/ast"
	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/sast"
)

var nodeLifecycleScript = regexp.MustCompile(`^node[ \t]+([a-zA-Z0-9_./-]+\.(?:js|cjs|mjs))$`)

func scanNodeLifecycleFlows(dir string, scripts map[string]string) []Signal {
	if len(scripts) == 0 {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	var evidence []model.AdvisoryEvidence
	seen := make(map[string]bool)
	for _, hook := range npmLifecycleHooks {
		m := nodeLifecycleScript.FindStringSubmatch(strings.TrimSpace(scripts[hook]))
		if len(m) != 2 || strings.HasPrefix(m[1], "-") {
			continue
		}
		path := filepath.FromSlash(m[1])
		if !filepath.IsLocal(path) || filepath.Clean(path) == "." {
			continue
		}
		path = filepath.Clean(path)
		if seen[path] {
			continue
		}
		seen[path] = true
		file := readNodeHook(root, path)
		for _, flow := range sast.FindNodeInstallNetworkFlows(file) {
			evidence = append(evidence, model.AdvisoryEvidence{
				File: filepath.ToSlash(path), Line: flow.SinkLine,
				Note: fmt.Sprintf("%s references this script; possible flow from environment input at line %d to an outgoing request", hook, flow.SourceLine),
			})
			if len(evidence) == 16 {
				break
			}
		}
		if len(evidence) == 16 {
			break
		}
	}
	if len(evidence) == 0 {
		return nil
	}
	return []Signal{{
		Rule: "AISAI-MAL-NPM-INSTALL-ENV-NETWORK", Severity: model.SeverityHigh,
		Summary:           "A Node lifecycle script can pass environment-derived data into a request",
		Evidence:          evidence,
		FalsePositiveNote: "Build metadata, proxy configuration, and authenticated requests to official build services can be legitimate. Check which values are sent and where.",
	}}
}

func readNodeHook(root *os.Root, path string) *ast.File {
	const maxScriptBytes = 128 << 10
	info, err := root.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxScriptBytes {
		return nil
	}
	file, err := root.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxScriptBytes+1))
	if err != nil || len(data) > maxScriptBytes {
		return nil
	}
	parsed, _ := ast.ParseString(filepath.ToSlash(path), string(data))
	return parsed
}
