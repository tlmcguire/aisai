package registry

import (
	"context"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestRegistrySearchUsesCatalogNamesAndBoundedRequests(t *testing.T) {
	for _, tc := range []struct {
		ecosystem, endpoint, param, query, sent, body string
		want                                          []string
	}{
		{Go, "pkg.go.dev/v1/search", "q", "http client", "http client",
			`{"items":[{"packagePath":"net/http","modulePath":"std"},{"packagePath":"example.org/client/pkg","modulePath":"example.org/client"},{"modulePath":"example.org/client"}]}`, []string{"example.org/client"}},
		{Maven, "search.maven.org/solrsearch/select", "q", "org.example:client", `g:"org.example" AND a:"client"`,
			`{"response":{"docs":[{"g":"org.example","a":"client"},{"g":"bad/group","a":"client"}]}}`, []string{"org.example:client"}},
		{Gem, "rubygems.org/api/v1/search/autocomplete", "query", "http & json", "http & json",
			`["http","http","bad/name","http-json"]`, []string{"http", "http-json"}},
		{Composer, "packagist.org/search.json", "q", "http client", "http client",
			`{"results":[{"name":"Example/Client","repository":"https://ignored.invalid"},{"name":"too/many/parts"}]}`, []string{"example/client"}},
		{NuGet, "api-v2v3search-0.nuget.org/query", "q", "http client", "http client",
			`{"data":[{"id":"Example.Client"},{"id":"bad/name"}]}`, []string{"Example.Client"}},
	} {
		t.Run(tc.ecosystem, func(t *testing.T) {
			calls := 0
			transport := mavenTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.Scheme != "https" || req.URL.Host+req.URL.Path != tc.endpoint || req.URL.Query().Get(tc.param) != tc.sent {
					t.Fatalf("unexpected upstream request %s", req.URL)
				}
				if _, ok := req.Context().Deadline(); !ok {
					t.Fatal("search is missing a deadline")
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})
			var reg Registry
			var err error
			switch tc.ecosystem {
			case Go:
				reg, err = NewGo(GoOptions{Transport: transport})
			case Maven:
				reg, err = NewMaven(MavenOptions{Transport: transport})
			case Gem:
				reg, err = NewGem(GemOptions{Transport: transport})
			case Composer:
				reg, err = NewComposer(ComposerOptions{Transport: transport})
			case NuGet:
				reg, err = NewNuGet(NuGetOptions{Transport: transport})
			}
			if err != nil {
				t.Fatal(err)
			}
			searcher := reg.(Searcher)
			for _, query := range []string{"  ", "with\nnewline", strings.Repeat("x", 129)} {
				if _, err := SearchPackages(context.Background(), searcher, query); err != ErrSearchQuery {
					t.Fatalf("query %q error = %v", query, err)
				}
			}
			got, err := SearchPackages(context.Background(), searcher, tc.query)
			if err != nil || calls != 1 || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, %v, %d requests; want %v", got, err, calls, tc.want)
			}
		})
	}
}
