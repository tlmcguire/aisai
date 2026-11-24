package audit

import (
	"os"
	"path/filepath"

	"github.com/tlmcguire/aisai/internal/malicious"
	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/registry"
)

// packageSignals runs the W12 malicious-package checks for one dependency.
//
// The install-hook scan needs the extracted source, so it runs only when the
// archive is on disk. Archives often wrap their files in one folder
// (npm's "package/", for example), so the hook scan looks at the extraction
// root and its immediate subfolders. The typosquat check needs only the name.
//
// A signal is a cautious observation, never a confirmed attack; each one
// carries its own false-positive note from the malicious package.
func packageSignals(dir string, p model.Package) []malicious.Signal {
	eco := registry.Normalize(p.Ecosystem)
	var out []malicious.Signal
	if dir != "" {
		out = append(out, malicious.ScanInstallHooks(dir, eco)...)
		if entries, err := os.ReadDir(dir); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					out = append(out, malicious.ScanInstallHooks(filepath.Join(dir, e.Name()), eco)...)
				}
			}
		}
	}
	out = append(out, malicious.CheckTyposquat(eco, p.Name)...)
	return out
}

// dependencySignalAdvisories turns the W12 signals of every dependency into
// advisories with Kind "malicious", so the UI and the reports keep them apart
// from CVEs. The local project itself is never scanned as a dependency.
func (m *Manager) dependencySignalAdvisories(a *Audit, pkgs []model.Package) map[model.PURL][]model.Advisory {
	out := map[model.PURL][]model.Advisory{}
	for _, p := range pkgs {
		if p.Ecosystem == "local" || p.Source == "path" || p.Source == "git" {
			continue
		}
		dir := ""
		if p.Source == "" || p.Source == "registry" {
			candidate := filepath.Join(sandboxDir(a.Root), safeDirName(p.Name, p.Version))
			if info, err := os.Stat(candidate); err == nil && info.IsDir() {
				dir = candidate
			}
		}
		for _, sig := range packageSignals(dir, p) {
			out[p.PURL] = append(out[p.PURL], sig.ToAdvisory(p.PURL))
		}
	}
	return out
}
