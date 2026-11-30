package advisory

import (
	"encoding/json"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tlmcguire/aisai/internal/model"
)

// SourceRecord tracks when an advisory or risk source was last refreshed.
type SourceRecord struct {
	Name       string        `json:"name"`
	LastSynced time.Time     `json:"lastSynced"`
	MaxAge     time.Duration `json:"maxAge"`
}

// IsStale reports whether the source is older than its expected refresh interval.
func (s SourceRecord) IsStale(now time.Time) bool {
	if s.LastSynced.IsZero() {
		return true
	}
	if s.MaxAge <= 0 {
		return false
	}
	return now.Sub(s.LastSynced) > s.MaxAge
}

// MergeAdvisories deduplicates advisories across multiple sources (OSV, GHSA,
// NVD, PyPI, Go vuln DB) by ID or shared alias (CVE/GHSA), merging their
// Sources, Aliases, CWEs, and FixedIn lists while keeping the highest severity.
func MergeAdvisories(groups ...[]model.Advisory) []model.Advisory {
	var merged []model.Advisory
	indexByKey := make(map[string]int)

	keysOf := func(a model.Advisory) []string {
		out := make([]string, 0, 1+len(a.Aliases))
		if a.ID != "" {
			out = append(out, strings.ToUpper(a.ID))
		}
		for _, al := range a.Aliases {
			if al != "" {
				out = append(out, strings.ToUpper(al))
			}
		}
		return out
	}

	for _, group := range groups {
		for _, adv := range group {
			keys := keysOf(adv)
			idx := -1
			for _, k := range keys {
				if existing, ok := indexByKey[k]; ok {
					idx = existing
					break
				}
			}
			if idx < 0 {
				copyAdv := adv
				copyAdv.Sources = normalizeSources(adv.Source, adv.Sources)
				copyAdv.Records = append([]model.AdvisoryRecord(nil), adv.Records...)
				merged = append(merged, copyAdv)
				idx = len(merged) - 1
				for _, k := range keys {
					indexByKey[k] = idx
				}
				continue
			}

			dst := &merged[idx]
			dst.Severity = model.MaxSeverity(dst.Severity, adv.Severity)
			if dst.Summary == "" {
				dst.Summary = adv.Summary
			}
			if dst.URL == "" {
				dst.URL = adv.URL
			}
			if dst.Published == "" {
				dst.Published = adv.Published
			}
			if adv.Modified > dst.Modified {
				dst.Modified = adv.Modified
			}
			dst.Withdrawn = dst.Withdrawn || adv.Withdrawn
			dst.Sources = unionSorted(dst.Sources, normalizeSources(adv.Source, adv.Sources))
			dst.Records = append(dst.Records, adv.Records...)
			dst.Affected = preferredRange(dst.Affected, adv.Affected)
			dst.Aliases = unionSorted(dst.Aliases, append([]string{adv.ID}, adv.Aliases...))
			dst.CWE = unionSorted(dst.CWE, adv.CWE)
			dst.FixedIn = unionSorted(dst.FixedIn, adv.FixedIn)
			dst.Symbols = unionSorted(dst.Symbols, adv.Symbols)
			if dst.SymbolSource == "" && adv.SymbolSource != "" {
				dst.SymbolSource = adv.SymbolSource
			}
			for _, k := range keys {
				indexByKey[k] = idx
			}
		}
	}

	return merged
}

func preferredRange(current, candidate *model.AffectedRange) *model.AffectedRange {
	if candidate == nil {
		return current
	}
	if current == nil || (current.Exact == "" && candidate.Exact != "") {
		return candidate
	}
	if current.Exact != "" {
		return current
	}
	// A strictly contained interval is more specific. Incomparable
	// intervals stay in source order and are both visible in provenance.
	lower := compareVersions(candidate.Introduced, current.Introduced)
	cc, ccInclusive := rangeEnd(*current)
	nc, ncInclusive := rangeEnd(*candidate)
	upper := 0
	switch {
	case cc == "" && nc != "":
		upper = -1
	case cc != "" && nc == "":
		upper = 1
	case cc != "":
		upper = compareVersions(nc, cc)
		if upper == 0 && ncInclusive != ccInclusive {
			upper = 1
			if !ncInclusive {
				upper = -1
			}
		}
	}
	if lower >= 0 && upper <= 0 && (lower > 0 || upper < 0) {
		return candidate
	}
	return current
}

func rangeEnd(r model.AffectedRange) (string, bool) {
	switch {
	case r.Fixed != "":
		return r.Fixed, false
	case r.Last != "":
		return r.Last, true
	default:
		return r.Limit, false
	}
}

func rangeContains(r model.AffectedRange, version string) bool {
	if r.Exact != "" {
		return r.Exact == version
	}
	if r.Introduced != "0" && compareVersions(version, r.Introduced) < 0 {
		return false
	}
	end, inclusive := rangeEnd(r)
	if end == "" {
		return true
	}
	comparison := compareVersions(version, end)
	return comparison < 0 || (inclusive && comparison == 0)
}

func normalizeSources(primary string, list []string) []string {
	all := make([]string, 0, len(list)+1)
	if primary != "" {
		all = append(all, primary)
	}
	all = append(all, list...)
	return unionSorted(nil, all)
}

func unionSorted(a, b []string) []string {
	seen := make(map[string]struct{}, len(a)+len(b))
	var out []string
	for _, s := range a {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	for _, s := range b {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// LoadEPSSSnapshot reads an offline EPSS JSON snapshot and returns a map keyed
// by uppercase CVE ID along with the snapshot date.
func LoadEPSSSnapshot(path string) (map[string]model.EPSS, string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	var doc struct {
		Data []struct {
			CVE        string `json:"cve"`
			EPSS       string `json:"epss"`
			Percentile string `json:"percentile"`
			Date       string `json:"date"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, "", err
	}
	out := make(map[string]model.EPSS, len(doc.Data))
	date := ""
	for _, row := range doc.Data {
		score, _ := strconv.ParseFloat(row.EPSS, 64)
		pct, _ := strconv.ParseFloat(row.Percentile, 64)
		if date == "" && row.Date != "" {
			date = row.Date
		}
		out[strings.ToUpper(row.CVE)] = model.EPSS{
			Score:      score,
			Percentile: pct,
			Date:       row.Date,
		}
	}
	return out, date, nil
}

// LoadKEVSnapshot reads an offline CISA KEV JSON catalog and returns a map
// keyed by uppercase CVE ID along with the catalog release date.
func LoadKEVSnapshot(path string) (map[string]model.KEV, string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	var doc struct {
		DateReleased    string `json:"dateReleased"`
		Vulnerabilities []struct {
			CVEID     string `json:"cveID"`
			DateAdded string `json:"dateAdded"`
		} `json:"vulnerabilities"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, "", err
	}
	out := make(map[string]model.KEV, len(doc.Vulnerabilities))
	for _, v := range doc.Vulnerabilities {
		out[strings.ToUpper(v.CVEID)] = model.KEV{ListedOn: v.DateAdded}
	}
	return out, doc.DateReleased, nil
}

// EnrichRiskSignals attaches EPSS scores and CISA KEV flags to advisories
// matching by ID or CVE alias, keeping them as separate signals next to severity.
func EnrichRiskSignals(advs []model.Advisory, epss map[string]model.EPSS, kev map[string]model.KEV) {
	for i := range advs {
		candidates := make([]string, 0, 1+len(advs[i].Aliases))
		candidates = append(candidates, strings.ToUpper(advs[i].ID))
		for _, al := range advs[i].Aliases {
			candidates = append(candidates, strings.ToUpper(al))
		}
		for _, id := range candidates {
			if advs[i].EPSS == nil {
				if e, ok := epss[id]; ok {
					ec := e
					advs[i].EPSS = &ec
				}
			}
			if advs[i].KEV == nil {
				if k, ok := kev[id]; ok {
					kc := k
					advs[i].KEV = &kc
				}
			}
		}
	}
}

// FilterWithdrawn hides withdrawn advisories by default unless includeWithdrawn is true.
func FilterWithdrawn(advs []model.Advisory, includeWithdrawn bool) []model.Advisory {
	if includeWithdrawn {
		out := make([]model.Advisory, len(advs))
		copy(out, advs)
		return out
	}
	var out []model.Advisory
	for _, a := range advs {
		if !a.Withdrawn {
			out = append(out, a)
		}
	}
	return out
}

// VEXAnalysis holds the CycloneDX 1.6 VEX analysis block for one vulnerability.
type VEXAnalysis struct {
	State         string `json:"state"`
	Justification string `json:"justification,omitempty"`
	Detail        string `json:"detail,omitempty"`
}

// VEXVulnerability is one vulnerability entry in a CycloneDX 1.6 VEX document.
type VEXVulnerability struct {
	ID       string      `json:"id"`
	Source   string      `json:"source,omitempty"`
	Affects  []string    `json:"affects,omitempty"`
	Analysis VEXAnalysis `json:"analysis"`
}

// CycloneDX16VEX is a CycloneDX 1.6 VEX document generated from advisories and
// W11 reachability classifications.
type CycloneDX16VEX struct {
	BOMFormat       string             `json:"bomFormat"`
	SpecVersion     string             `json:"specVersion"`
	Version         int                `json:"version"`
	Vulnerabilities []VEXVulnerability `json:"vulnerabilities"`
}

// BuildCycloneDX16VEX constructs a CycloneDX 1.6 VEX document from advisories,
// mapping W11 reachability statuses to CycloneDX VEX states and justifications.
func BuildCycloneDX16VEX(advs []model.Advisory) CycloneDX16VEX {
	doc := CycloneDX16VEX{
		BOMFormat:   "CycloneDX",
		SpecVersion: "1.6",
		Version:     1,
	}
	for _, a := range advs {
		if a.Withdrawn {
			continue
		}
		analysis := VEXAnalysis{State: "in_triage"}
		if a.Reach != nil {
			switch a.Reach.Status {
			case "unreachable", "not-referenced", "not-imported":
				analysis.State = "not_affected"
				analysis.Justification = "code_not_reachable"
				analysis.Detail = a.Reach.Reason
			case "reachable", "referenced", "imported":
				analysis.State = "exploitable"
				analysis.Detail = a.Reach.Reason
			default:
				analysis.State = "in_triage"
				analysis.Detail = a.Reach.Reason
			}
		}
		var affects []string
		if a.Package != "" {
			affects = []string{string(a.Package)}
		}
		doc.Vulnerabilities = append(doc.Vulnerabilities, VEXVulnerability{
			ID:       a.ID,
			Source:   a.Source,
			Affects:  affects,
			Analysis: analysis,
		})
	}
	return doc
}
