package advisory

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"

	"github.com/tlmcguire/aisai/internal/model"
)

const maxOSVPages = 64
const osvQueriesPerBatch = 100

// ErrBatchUnsupported allows callers to use individual queries for mirrors
// which do not provide the batch endpoint.
var ErrBatchUnsupported = errors.New("osv batch queries are unavailable on this endpoint")

// PackageVersion identifies a registry release for advisory lookup.
type PackageVersion struct {
	Ecosystem string
	Name      string
	Version   string
}

// BatchResult holds the response or error for one release.
type BatchResult struct {
	Advisories []model.Advisory
	Err        error
}

var validOSVID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,199}$`)

// QueryBatch retrieves exact release advisories in input order. It hydrates
// the full record once per unique ID, using serial calls to avoid a burst of
// detail requests. Offline mode uses the existing local lookup.
func (c *Client) QueryBatch(ctx context.Context, packages []PackageVersion) ([]BatchResult, error) {
	out := make([]BatchResult, len(packages))
	if c.offline || len(packages) < 2 {
		for i, p := range packages {
			out[i].Advisories, out[i].Err = c.QueryFor(ctx, p.Ecosystem, p.Name, p.Version)
		}
		return out, nil
	}

	type hydrated struct {
		record osvVuln
		err    error
	}
	records := map[string]hydrated{}
	for start := 0; start < len(packages); start += osvQueriesPerBatch {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		end := start + osvQueriesPerBatch
		if end > len(packages) {
			end = len(packages)
		}
		batches, err := c.findBatchIDs(ctx, packages[start:end])
		if err != nil {
			if errors.Is(err, ErrBatchUnsupported) {
				return nil, err
			}
			for i := start; i < end; i++ {
				out[i].Err = err
			}
			var status *osvHTTPError
			if errors.As(err, &status) && status.status == http.StatusTooManyRequests {
				for i := end; i < len(out); i++ {
					out[i].Err = err
				}
				break
			}
			continue
		}
		for j, ids := range batches {
			var vulns []osvVuln
			result := &out[start+j]
			for _, id := range ids {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				rec, ok := records[id]
				if !ok {
					rec.record, rec.err = c.osvDetails(ctx, id)
					records[id] = rec
				}
				if rec.err != nil {
					result.Err = rec.err
					var status *osvHTTPError
					if errors.As(rec.err, &status) && status.status == http.StatusTooManyRequests {
						for i := start + j + 1; i < len(out); i++ {
							out[i].Err = rec.err
						}
						return out, nil
					}
					break
				}
				vulns = append(vulns, rec.record)
			}
			if result.Err == nil {
				p := packages[start+j]
				result.Advisories = convertForPackage(vulns, osvEcosystem(p.Ecosystem), p.Name, p.Version)
			}
		}
	}
	return out, nil
}

func (c *Client) osvDetails(ctx context.Context, id string) (osvVuln, error) {
	var record osvVuln
	if !validOSVID.MatchString(id) {
		return record, errors.New("osv returned an invalid advisory identifier")
	}
	if err := c.osvRequest(ctx, http.MethodGet, "/v1/vulns/"+url.PathEscape(id), nil, &record); err != nil {
		return record, err
	}
	if record.ID != id {
		return osvVuln{}, fmt.Errorf("osv detail response did not match advisory %s", id)
	}
	return record, nil
}

func osvEcosystem(ecosystem string) string {
	if ecosystem == "" {
		return "PyPI"
	}
	return ecosystem
}

func (c *Client) findBatchIDs(ctx context.Context, packages []PackageVersion) ([][]string, error) {
	type request struct {
		Queries []osvQuery `json:"queries"`
	}
	type response struct {
		Results []osvResponse `json:"results"`
	}
	type pendingQuery struct {
		index int
		query osvQuery
		pages map[string]bool
		ids   map[string]bool
	}
	results := make([][]string, len(packages))
	pending := make([]pendingQuery, 0, len(packages))
	for i, p := range packages {
		if p.Version == "" {
			continue
		}
		pending = append(pending, pendingQuery{
			index: i,
			query: osvQuery{Package: osvPackage{Name: p.Name, Ecosystem: osvEcosystem(p.Ecosystem)}, Version: p.Version},
			pages: map[string]bool{}, ids: map[string]bool{},
		})
	}
	for page := 0; page < maxOSVPages && len(pending) > 0; page++ {
		body := request{Queries: make([]osvQuery, len(pending))}
		for i := range pending {
			body.Queries[i] = pending[i].query
		}
		var got response
		if err := c.osvRequest(ctx, http.MethodPost, "/v1/querybatch", body, &got); err != nil {
			var status *osvHTTPError
			if page == 0 && errors.As(err, &status) {
				switch status.status {
				case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
					return nil, ErrBatchUnsupported
				}
			}
			return nil, err
		}
		if len(got.Results) != len(pending) {
			if page == 0 && got.Results == nil {
				return nil, ErrBatchUnsupported
			}
			return nil, fmt.Errorf("osv expected %d batch results, received %d", len(pending), len(got.Results))
		}
		next := pending[:0]
		for i, item := range got.Results {
			p := pending[i]
			for _, vuln := range item.Vulns {
				if !p.ids[vuln.ID] {
					results[p.index] = append(results[p.index], vuln.ID)
					p.ids[vuln.ID] = true
				}
			}
			if item.NextPageToken == "" {
				continue
			}
			if p.pages[item.NextPageToken] {
				return nil, errors.New("osv returned a repeated batch pagination token")
			}
			p.pages[item.NextPageToken] = true
			p.query.PageToken = item.NextPageToken
			next = append(next, p)
		}
		pending = next
	}
	if len(pending) > 0 {
		return nil, fmt.Errorf("osv exceeded %d batch pages", maxOSVPages)
	}
	return results, nil
}
