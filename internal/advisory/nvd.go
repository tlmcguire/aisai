package advisory

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/tlmcguire/aisai/internal/model"
)

// DefaultNVDURL is the public NVD 2.0 API root.
const DefaultNVDURL = "https://services.nvd.nist.gov"

// NVDOptions configures the NVD client.
type NVDOptions struct {
	// BaseURL is the API root. It defaults to DefaultNVDURL.
	BaseURL string
	// APIKey raises NVD's rate limit when set. It is sent in a header only.
	APIKey string
	// MinInterval is the gap between two requests. NVD allows about five
	// requests in a rolling 30 seconds without a key, so the default is six
	// seconds; with a key it is 600 milliseconds.
	MinInterval time.Duration
	// Timeout bounds one request. Zero means 20 seconds.
	Timeout time.Duration
}

// NVDClient reads CVE records from NVD: their CVSS vector and score, and their
// CWE weaknesses. It keeps every answer in memory for the life of the client,
// so one CVE is asked for once.
type NVDClient struct {
	base     string
	apiKey   string
	interval time.Duration
	http     *http.Client

	mu    sync.Mutex
	last  time.Time
	cache map[string]*NVDRecord
}

// NVDRecord is what NVD says about one CVE.
type NVDRecord struct {
	ID           string
	CVSSVector   string
	CVSSScore    float64
	CVSSSeverity string
	CWEs         []string
	Published    string
	Modified     string
}

// NewNVD returns a client for the NVD 2.0 API.
func NewNVD(opts NVDOptions) *NVDClient {
	base := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if base == "" {
		base = DefaultNVDURL
	}
	interval := opts.MinInterval
	if interval == 0 {
		interval = 6 * time.Second
		if opts.APIKey != "" {
			interval = 600 * time.Millisecond
		}
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	return &NVDClient{
		base:     base,
		apiKey:   opts.APIKey,
		interval: interval,
		http:     &http.Client{Timeout: timeout},
		cache:    map[string]*NVDRecord{},
	}
}

// Lookup returns the NVD record for one CVE identifier. An identifier NVD does
// not know is an error, not an empty record: the caller must not read the
// absence of data as a claim about the CVE.
func (c *NVDClient) Lookup(ctx context.Context, cve string) (*NVDRecord, error) {
	cve = strings.ToUpper(strings.TrimSpace(cve))
	if !strings.HasPrefix(cve, "CVE-") {
		return nil, fmt.Errorf("nvd: %q is not a CVE identifier", cve)
	}
	c.mu.Lock()
	if rec, ok := c.cache[cve]; ok {
		c.mu.Unlock()
		return rec, nil
	}
	c.mu.Unlock()

	if err := c.wait(ctx); err != nil {
		return nil, err
	}
	endpoint := c.base + "/rest/json/cves/2.0?cveId=" + url.QueryEscape(cve)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "aisai (+https://github.com/tlmcguire/aisai)")
	if c.apiKey != "" {
		req.Header.Set("apiKey", c.apiKey)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("nvd: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("nvd: %s for %s", resp.Status, cve)
	}
	var doc nvdResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&doc); err != nil {
		return nil, fmt.Errorf("nvd: decode %s: %w", cve, err)
	}
	if len(doc.Vulnerabilities) == 0 {
		return nil, fmt.Errorf("nvd: %s: not found", cve)
	}
	rec := parseNVD(doc.Vulnerabilities[0].CVE)
	c.mu.Lock()
	c.cache[cve] = rec
	c.mu.Unlock()
	return rec, nil
}

// wait enforces the minimum gap between requests across goroutines.
func (c *NVDClient) wait(ctx context.Context) error {
	c.mu.Lock()
	next := c.last.Add(c.interval)
	now := time.Now()
	if next.Before(now) {
		next = now
	}
	c.last = next
	c.mu.Unlock()
	d := time.Until(next)
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type nvdResponse struct {
	Vulnerabilities []struct {
		CVE nvdCVE `json:"cve"`
	} `json:"vulnerabilities"`
}

type nvdCVE struct {
	ID        string `json:"id"`
	Published string `json:"published"`
	Modified  string `json:"lastModified"`
	Metrics   struct {
		V31 []nvdMetric `json:"cvssMetricV31"`
		V40 []nvdMetric `json:"cvssMetricV40"`
		V2  []nvdMetric `json:"cvssMetricV2"`
	} `json:"metrics"`
	Weaknesses []struct {
		Description []struct {
			Lang  string `json:"lang"`
			Value string `json:"value"`
		} `json:"description"`
	} `json:"weaknesses"`
}

type nvdMetric struct {
	CVSSData struct {
		BaseScore    float64 `json:"baseScore"`
		BaseSeverity string  `json:"baseSeverity"`
		VectorString string  `json:"vectorString"`
	} `json:"cvssData"`
}

// parseNVD takes the newest CVSS metric available (3.1, then 4.0, then 2.0)
// and every CWE value NVD lists, without the "NVD-CWE-" placeholders.
func parseNVD(c nvdCVE) *NVDRecord {
	rec := &NVDRecord{ID: c.ID, Published: c.Published, Modified: c.Modified}
	for _, set := range [][]nvdMetric{c.Metrics.V40, c.Metrics.V31, c.Metrics.V2} {
		if len(set) > 0 {
			d := set[0].CVSSData
			rec.CVSSVector, rec.CVSSScore, rec.CVSSSeverity = d.VectorString, d.BaseScore, strings.ToLower(d.BaseSeverity)
			break
		}
	}
	seen := map[string]bool{}
	for _, w := range c.Weaknesses {
		for _, d := range w.Description {
			v := strings.TrimSpace(d.Value)
			if strings.HasPrefix(v, "CWE-") && !seen[v] {
				seen[v] = true
				rec.CWEs = append(rec.CWEs, v)
			}
		}
	}
	return rec
}

// EnrichFromNVD fills in what an advisory lacks from NVD: its CWE list, its
// CVSS vector and score, and its severity when no source gave one. Values the
// advisory already has are never overwritten. A CVE NVD cannot answer for is
// left as it was, and the function reports how many it could not read.
func EnrichFromNVD(ctx context.Context, c *NVDClient, advs []model.Advisory) (failed int) {
	for i := range advs {
		cve := cveOf(advs[i])
		if cve == "" || !needsNVD(advs[i]) {
			continue
		}
		rec, err := c.Lookup(ctx, cve)
		if err != nil {
			if ctx.Err() != nil {
				return failed
			}
			failed++
			continue
		}
		a := &advs[i]
		a.Records = append(a.Records, model.AdvisoryRecord{
			Source: "nvd", ID: rec.ID, Published: rec.Published, Modified: rec.Modified,
			Severity: unionSorted(nil, []string{rec.CVSSSeverity, rec.CVSSVector}),
		})
		a.Sources = normalizeSources(a.Source, append(a.Sources, "nvd"))
		if len(a.CWE) == 0 {
			a.CWE = append([]string(nil), rec.CWEs...)
		}
		if a.CVSSVector == "" {
			a.CVSSVector = rec.CVSSVector
			a.CVSSScore = rec.CVSSScore
		}
		if a.Severity == "" && rec.CVSSSeverity != "" {
			a.Severity = model.Severity(rec.CVSSSeverity)
		}
	}
	return failed
}

func needsNVD(a model.Advisory) bool {
	return len(a.CWE) == 0 || a.CVSSVector == "" || a.Severity == ""
}

// cveOf returns the CVE identifier of an advisory, from its ID or aliases.
func cveOf(a model.Advisory) string {
	if strings.HasPrefix(strings.ToUpper(a.ID), "CVE-") {
		return strings.ToUpper(a.ID)
	}
	for _, al := range a.Aliases {
		if strings.HasPrefix(strings.ToUpper(al), "CVE-") {
			return strings.ToUpper(al)
		}
	}
	return ""
}
