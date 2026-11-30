package advisory

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type batchTransport func(*http.Request) (*http.Response, error)

func (f batchTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestQueryBatchKeepsPackageOrderAndHydratesSharedRecordsOnce(t *testing.T) {
	batchRequests, recordRequests := 0, 0
	client := New(Options{Transport: batchTransport(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.Path {
		case "/v1/querybatch":
			batchRequests++
			var query struct {
				Queries []osvQuery `json:"queries"`
			}
			if err := json.NewDecoder(r.Body).Decode(&query); err != nil {
				t.Fatal(err)
			}
			if batchRequests == 1 {
				if len(query.Queries) != 3 || query.Queries[1].Package.Name != "no-advisories" {
					t.Fatalf("unexpected initial query %+v", query.Queries)
				}
				body = `{"results":[{"vulns":[{"id":"OSV-A"}],"next_page_token":"one"},{"vulns":[]},{"vulns":[{"id":"OSV-A"}]}]}`
			} else {
				if len(query.Queries) != 1 || query.Queries[0].Package.Name != "one" || query.Queries[0].PageToken != "one" {
					t.Fatalf("unexpected continuation %+v", query.Queries)
				}
				body = `{"results":[{"vulns":[{"id":"OSV-A"},{"id":"OSV-B"}]}]}`
			}
		case "/v1/vulns/OSV-A":
			recordRequests++
			body = `{"id":"OSV-A","summary":"full advisory","affected":[{"package":{"ecosystem":"PyPI","name":"one"},"versions":["1"]},{"package":{"ecosystem":"npm","name":"three"},"versions":["3"]}]}`
		case "/v1/vulns/OSV-B":
			recordRequests++
			body = `{"id":"OSV-B","summary":"second advisory"}`
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})})
	results, err := client.QueryBatch(context.Background(), []PackageVersion{
		{Name: "one", Version: "1"},
		{Name: "no-advisories", Version: "2"},
		{Ecosystem: "npm", Name: "three", Version: "3"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []int{2, 0, 1} {
		if got := results[i]; got.Err != nil || len(got.Advisories) != want {
			t.Fatalf("result %d = %+v, want %d advisories", i, got, want)
		}
	}
	if last := results[2].Advisories[0]; last.Summary != "full advisory" || last.Affected == nil || last.Affected.Exact != "3" {
		t.Fatalf("incomplete or incorrectly attributed advisory: %+v", last)
	}
	if batchRequests != 2 || recordRequests != 2 {
		t.Fatalf("got %d batch and %d detail requests, want 2 each", batchRequests, recordRequests)
	}
}

func TestQueryBatchStopsWhenServiceThrottlesRequests(t *testing.T) {
	requests := 0
	client := New(Options{Transport: batchTransport(func(r *http.Request) (*http.Response, error) {
		requests++
		return &http.Response{StatusCode: http.StatusTooManyRequests, Body: http.NoBody}, nil
	})})
	packages := make([]PackageVersion, osvQueriesPerBatch+1)
	for i := range packages {
		packages[i] = PackageVersion{Name: "example", Version: "1"}
	}
	results, err := client.QueryBatch(context.Background(), packages)
	if err != nil || len(results) != len(packages) || results[0].Err == nil || results[len(results)-1].Err == nil || requests != 1 {
		t.Fatalf("expected one failed request and a reported error for all releases, got %d results, %d requests, err %v", len(results), requests, err)
	}
}
