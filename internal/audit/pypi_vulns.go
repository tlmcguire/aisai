package audit

import (
	"context"

	"github.com/tlmcguire/aisai/internal/model"
)

// pypiAdvisories returns the per-release vulnerabilities PyPI records for one
// package version, as advisories. A failure to read them is not an error for
// the audit: OSV still answers, and the PyPI list is simply empty.
func (m *Manager) pypiAdvisories(ctx context.Context, p model.Package) []model.Advisory {
	vulns, err := m.deps.PyPI.VersionVulnerabilities(ctx, p.Name, p.Version)
	if err != nil {
		return nil
	}
	out := make([]model.Advisory, 0, len(vulns))
	for _, v := range vulns {
		if v.ID == "" {
			continue
		}
		affected := model.AffectedRange{Source: "pypi", Exact: p.Version}
		out = append(out, model.Advisory{
			ID:        v.ID,
			Source:    "pypi",
			Sources:   []string{"pypi"},
			Records:   []model.AdvisoryRecord{{Source: "pypi", ID: v.ID, Version: p.Version, Ranges: []model.AffectedRange{affected}}},
			Affected:  &affected,
			Aliases:   append([]string(nil), v.Aliases...),
			Summary:   v.Summary,
			URL:       v.Link,
			FixedIn:   append([]string(nil), v.FixedIn...),
			Withdrawn: v.Withdrawn,
			Kind:      "cve",
		})
	}
	return out
}
