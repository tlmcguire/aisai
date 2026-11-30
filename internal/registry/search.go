package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
)

const searchLimit = 8

// Searcher is an optional discovery capability of a package registry.
type Searcher interface {
	Search(context.Context, string) ([]string, error)
}

// ErrSearchQuery identifies an empty, oversized or malformed query.
var ErrSearchQuery = errors.New("enter a registry search query of up to 128 bytes")

// SearchPackages searches a registry and returns a bounded list of package names.
func SearchPackages(ctx context.Context, searcher Searcher, query string) ([]string, error) {
	query = strings.TrimSpace(query)
	if query == "" || len(query) > 128 || strings.ContainsFunc(query, unicode.IsControl) {
		return nil, ErrSearchQuery
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	return searcher.Search(ctx, query)
}

func readSearchJSON(ctx context.Context, client *httpClient, endpoint string, params url.Values, result any) error {
	// Registry archive redirects have different trust policies. Search only
	// contacts the selected index endpoint and never follows a result URL.
	transportClient := *client.http
	transportClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	search := *client
	search.http = &transportClient
	return search.get(ctx, endpoint+"?"+params.Encode(), func(resp *http.Response) error {
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("unexpected registry search status %d", resp.StatusCode)
		}
		const maxSearchBytes = 1 << 20
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxSearchBytes+1))
		if err != nil {
			return err
		}
		if len(data) > maxSearchBytes {
			return fmt.Errorf("registry search result exceeds %d bytes", maxSearchBytes)
		}
		return json.Unmarshal(data, result)
	})
}

func searchNames[T any](rows []T, nameOf func(T) string) []string {
	names := make([]string, 0, min(len(rows), searchLimit))
	seen := make(map[string]bool, searchLimit)
	for _, row := range rows {
		name := nameOf(row)
		if name == "" || len(name) > 256 || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
		if len(names) == searchLimit {
			break
		}
	}
	return names
}

func (r *goRegistry) Search(ctx context.Context, query string) ([]string, error) {
	type packageResult struct {
		Module string `json:"modulePath"`
	}
	var result struct {
		Items []packageResult `json:"items"`
	}
	params := url.Values{"q": {query}, "limit": {"30"}}
	if err := readSearchJSON(ctx, r.http, "https://pkg.go.dev/v1/search", params, &result); err != nil {
		return nil, err
	}
	// Search returns packages. Audits acquire the owning module.
	return searchNames(result.Items, func(row packageResult) string {
		if validateGoModule(row.Module, "") != nil {
			return ""
		}
		return row.Module
	}), nil
}

func (r *mavenRegistry) Search(ctx context.Context, query string) ([]string, error) {
	type artifact struct {
		Group string `json:"g"`
		Name  string `json:"a"`
	}
	var result struct {
		Response struct {
			Docs []artifact `json:"docs"`
		} `json:"response"`
	}
	if _, _, err := mavenCoordinate(query); err == nil {
		group, artifact, _ := strings.Cut(query, ":")
		query = fmt.Sprintf("g:%q AND a:%q", group, artifact)
	}
	params := url.Values{"q": {query}, "rows": {"8"}, "wt": {"json"}}
	if err := readSearchJSON(ctx, r.http, "https://search.maven.org/solrsearch/select", params, &result); err != nil {
		return nil, err
	}
	return searchNames(result.Response.Docs, func(row artifact) string {
		name := row.Group + ":" + row.Name
		if _, _, err := mavenCoordinate(name); err != nil {
			return ""
		}
		return name
	}), nil
}

func (r *composerRegistry) Search(ctx context.Context, query string) ([]string, error) {
	type packageResult struct {
		Name string `json:"name"`
	}
	var result struct {
		Results []packageResult `json:"results"`
	}
	params := url.Values{"q": {query}, "per_page": {"8"}}
	if err := readSearchJSON(ctx, r.client, r.base+"/search.json", params, &result); err != nil {
		return nil, err
	}
	return searchNames(result.Results, func(row packageResult) string {
		name, _ := CanonicalComposerName(row.Name)
		return name
	}), nil
}

// Search returns gem names from the RubyGems autocomplete endpoint.
func (r *GemRegistry) Search(ctx context.Context, query string) ([]string, error) {
	var names []string
	if err := readSearchJSON(ctx, r.http, r.base+"/api/v1/search/autocomplete", url.Values{"query": {query}}, &names); err != nil {
		return nil, err
	}
	return searchNames(names, func(name string) string {
		if !gemName.MatchString(name) {
			return ""
		}
		return name
	}), nil
}

// Search returns canonical package IDs from nuget.org's public search endpoint.
func (r *NuGetRegistry) Search(ctx context.Context, query string) ([]string, error) {
	type packageResult struct {
		ID string `json:"id"`
	}
	var result struct {
		Data []packageResult `json:"data"`
	}
	params := url.Values{"q": {query}, "take": {"8"}, "prerelease": {"false"}, "semVerLevel": {"2.0.0"}}
	if err := readSearchJSON(ctx, r.http, "https://api-v2v3search-0.nuget.org/query", params, &result); err != nil {
		return nil, err
	}
	return searchNames(result.Data, func(row packageResult) string {
		name := strings.TrimSpace(row.ID)
		if _, err := normalizeNuGetName(name); err != nil {
			return ""
		}
		return name
	}), nil
}
