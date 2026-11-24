package advisory

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tlmcguire/aisai/internal/model"
)

func nvdFixture(t *testing.T, hits *int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(hits, 1)
		if r.URL.Path != "/rest/json/cves/2.0" {
			http.NotFound(w, r)
			return
		}
		switch r.URL.Query().Get("cveId") {
		case "CVE-2023-30861":
			_ = json.NewEncoder(w).Encode(map[string]any{"vulnerabilities": []map[string]any{{"cve": map[string]any{
				"id":        "CVE-2023-30861",
				"published": "2023-05-18T00:00:00.000",
				"metrics": map[string]any{
					"cvssMetricV31": []map[string]any{{"cvssData": map[string]any{
						"baseScore": 7.5, "baseSeverity": "HIGH", "vectorString": "CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:N/A:N",
					}}},
				},
				"weaknesses": []map[string]any{{"description": []map[string]any{
					{"lang": "en", "value": "CWE-200"},
					{"lang": "en", "value": "NVD-CWE-noinfo"},
				}}},
			}}}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"vulnerabilities": []any{}})
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// NVD fills what the advisory lacks, never overwrites what it has, and asks
// for each CVE once.
func TestNVDEnrichesMissingFieldsOnly(t *testing.T) {
	var hits int32
	srv := nvdFixture(t, &hits)
	c := NewNVD(NVDOptions{BaseURL: srv.URL, MinInterval: time.Nanosecond})

	advs := []model.Advisory{
		{ID: "GHSA-xxxx", Aliases: []string{"CVE-2023-30861"}, Severity: ""},
		{ID: "CVE-2023-30861", CWE: []string{"CWE-79"}, CVSSVector: "keep", Severity: model.SeverityLow},
	}
	if failed := EnrichFromNVD(context.Background(), c, advs); failed != 0 {
		t.Fatalf("failed = %d", failed)
	}
	if advs[0].CVSSVector == "" || advs[0].CVSSScore != 7.5 {
		t.Errorf("cvss not filled: %+v", advs[0])
	}
	if len(advs[0].CWE) != 1 || advs[0].CWE[0] != "CWE-200" {
		t.Errorf("cwe = %v, want [CWE-200] (NVD placeholders dropped)", advs[0].CWE)
	}
	if advs[0].Severity != model.SeverityHigh {
		t.Errorf("severity = %q, want high from CVSS", advs[0].Severity)
	}
	if advs[1].CVSSVector != "keep" || advs[1].CWE[0] != "CWE-79" || advs[1].Severity != model.SeverityLow {
		t.Errorf("existing values overwritten: %+v", advs[1])
	}
	if hits != 1 {
		t.Errorf("NVD asked %d times for one CVE, want 1", hits)
	}
}

// A CVE NVD does not know is counted as failed, not turned into empty data.
func TestNVDUnknownCVEIsAFailure(t *testing.T) {
	var hits int32
	srv := nvdFixture(t, &hits)
	c := NewNVD(NVDOptions{BaseURL: srv.URL, MinInterval: time.Nanosecond})
	advs := []model.Advisory{{ID: "CVE-2099-0001"}}
	if failed := EnrichFromNVD(context.Background(), c, advs); failed != 1 {
		t.Fatalf("failed = %d, want 1", failed)
	}
	if advs[0].CVSSVector != "" || len(advs[0].CWE) != 0 {
		t.Errorf("unknown CVE produced data: %+v", advs[0])
	}
}

// Requests are spaced by the configured interval, so NVD's limit is respected.
func TestNVDSpacesRequests(t *testing.T) {
	var hits int32
	srv := nvdFixture(t, &hits)
	c := NewNVD(NVDOptions{BaseURL: srv.URL, MinInterval: 60 * time.Millisecond})
	start := time.Now()
	for _, id := range []string{"CVE-2023-30861", "CVE-2099-1", "CVE-2099-2"} {
		_, _ = c.Lookup(context.Background(), id)
	}
	if elapsed := time.Since(start); elapsed < 110*time.Millisecond {
		t.Errorf("three lookups took %v, want at least two intervals", elapsed)
	}
}
