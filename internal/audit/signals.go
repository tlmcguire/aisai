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
// (npm's "package/", for example), so the hook scan handles that as well.
// The typosquat check needs only the name.
//
// A signal is a cautious observation, never a confirmed attack; each one
// carries its own false-positive note from the malicious package.
func packageSignals(root, dir string, p model.Package) []malicious.Signal {
	eco := registry.Normalize(p.Ecosystem)
	var out []malicious.Signal
	if dir != "" {
		if entries, err := os.ReadDir(dir); err == nil && len(entries) == 1 && entries[0].IsDir() {
			dir = filepath.Join(dir, entries[0].Name())
		}
		signals := malicious.ScanInstallHooks(dir, eco)
		for i := range signals {
			for j, evidence := range signals[i].Evidence {
				if evidence.File == "" {
					continue
				}
				rel, err := filepath.Rel(root, filepath.Join(dir, filepath.FromSlash(evidence.File)))
				if err == nil {
					signals[i].Evidence[j].File = filepath.ToSlash(rel)
				}
			}
		}
		out = append(out, signals...)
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
			candidate := filepath.Join(sandboxDir(a.Root), safePackageDirName(p.Name, p.Version, p.Ecosystem))
			if info, err := os.Stat(candidate); err == nil && info.IsDir() {
				dir = candidate
			}
		}
		for _, sig := range packageSignals(a.Root, dir, p) {
			out[p.PURL] = append(out[p.PURL], sig.ToAdvisory(p.PURL))
		}
	}
	return out
}
