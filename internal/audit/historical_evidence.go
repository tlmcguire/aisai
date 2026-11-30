package audit

import (
	"context"
	"errors"
	"sync"

	"github.com/tlmcguire/aisai/internal/registry"
)

// Keep a bounded record of what the registry returned for this audit. Signed
// or downloaded historical archives remain a separate data source.
const (
	maxHistoricalRecords      = 40_000
	maxHistoricalMetadataSize = 8 << 20
	maxHistoricalIdentifier   = 512
)

type historicalEvidence struct {
	mu                sync.Mutex
	releases          map[string][]registry.Release
	requirements      map[[2]string]recordedRequirements
	releaseCount      int
	requirementWeight int
}

type recordedRequirements struct {
	requirements []registry.Req
	notes        []string
	size         int
}

type recordedHistorian struct {
	source   registry.Historian
	evidence *historicalEvidence
}

func (h recordedHistorian) Timeline(ctx context.Context, name string) ([]registry.Release, error) {
	live, err := h.source.Timeline(ctx, name)
	if err != nil && !errors.Is(err, registry.ErrNotFound) {
		return nil, err
	}

	archive := h.evidence
	archive.mu.Lock()
	defer archive.mu.Unlock()
	remembered := archive.releases[name]
	if err != nil && len(remembered) == 0 {
		return nil, err
	}

	// A successful reread can report the same release as yanked or absent.
	// Preserve a dated observation if the listing no longer supplies it.
	current := make(map[string]int, len(live))
	out := append([]registry.Release(nil), live...)
	for i := range out {
		current[out[i].Version] = i
	}
	for _, release := range remembered {
		if index, found := current[release.Version]; !found {
			release.Removed = true
			out = append(out, release)
		} else if out[index].Published.IsZero() {
			out[index].Published = release.Published
		}
	}
	dated := make([]registry.Release, 0, len(out))
	for _, release := range out {
		if !release.Published.IsZero() && len(release.Version) <= maxHistoricalIdentifier {
			dated = append(dated, release)
		}
	}
	if len(name) <= maxHistoricalIdentifier && len(dated) != 0 &&
		archive.releaseCount-len(remembered)+len(dated) <= maxHistoricalRecords {
		if archive.releases == nil {
			archive.releases = make(map[string][]registry.Release)
		}
		archive.releases[name] = dated
		archive.releaseCount += len(dated) - len(remembered)
	}
	return out, nil
}

func (h recordedHistorian) Requirements(ctx context.Context, name, version string) ([]registry.Req, []string, error) {
	requirements, notes, err := h.source.Requirements(ctx, name, version)
	key := [2]string{name, version}
	archive := h.evidence
	archive.mu.Lock()
	defer archive.mu.Unlock()
	previous, known := archive.requirements[key]
	if err != nil {
		if !known || !errors.Is(err, registry.ErrNotFound) {
			return nil, nil, err
		}
		notes = append([]string(nil), previous.notes...)
		notes = append(notes, "using requirements recorded before the registry stopped serving this release")
		return append([]registry.Req(nil), previous.requirements...), notes, nil
	}
	size := len(name) + len(version) + 80
	for _, req := range requirements {
		size += len(req.Name) + len(req.Spec) + 32
	}
	for _, note := range notes {
		size += len(note) + 16
	}
	if archive.requirementWeight-previous.size+size <= maxHistoricalMetadataSize {
		if archive.requirements == nil {
			archive.requirements = make(map[[2]string]recordedRequirements)
		}
		archive.requirements[key] = recordedRequirements{
			requirements: append([]registry.Req(nil), requirements...),
			notes:        append([]string(nil), notes...),
			size:         size,
		}
		archive.requirementWeight += size - previous.size
	}
	return requirements, notes, nil
}
