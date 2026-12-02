package deps

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/registry"
)

// EnrichProject fills release metadata for one published package using deps.dev.
// Repository and scorecard data are attached only when the source project is
// unambiguous. Callers can keep the package when an optional lookup fails.
func (r *Resolver) EnrichProject(ctx context.Context, pkg model.Package) model.Package {
	var version struct {
		Licenses        []string `json:"licenses"`
		RelatedProjects []struct {
			Key struct {
				ID string `json:"id"`
			} `json:"projectKey"`
			Type       string `json:"relationType"`
			Provenance string `json:"relationProvenance"`
		} `json:"relatedProjects"`
	}
	path := fmt.Sprintf("/v3/systems/%s/packages/%s/versions/%s", registry.DepsDevSystem(pkg.Ecosystem),
		url.PathEscape(pkg.Name), url.PathEscape(pkg.Version))
	if err := r.getProjectJSON(ctx, path, &version); err != nil {
		return pkg
	}
	if pkg.License == "" {
		pkg.License = strings.Join(version.Licenses, ", ")
	}
	projectID, rank, ambiguous := "", 0, false
	for _, project := range version.RelatedProjects {
		if project.Type != "SOURCE_REPO" || project.Key.ID == "" {
			continue
		}
		priority := 1
		switch project.Provenance {
		case "GO_ORIGIN", "SLSA_ATTESTATION", "PYPI_PUBLISH_ATTESTATION", "RUBYGEMS_PUBLISH_ATTESTATION":
			priority = 2
		}
		if priority > rank {
			projectID, rank, ambiguous = project.Key.ID, priority, false
		} else if priority == rank && project.Key.ID != projectID {
			ambiguous = true
		}
	}
	if projectID == "" || ambiguous {
		return pkg
	}
	var project struct {
		License     string `json:"license"`
		Description string `json:"description"`
		Homepage    string `json:"homepage"`
		Scorecard   *struct {
			Date         string   `json:"date"`
			OverallScore *float64 `json:"overallScore"`
		} `json:"scorecard"`
	}
	if err := r.getProjectJSON(ctx, "/v3/projects/"+url.PathEscape(projectID), &project); err != nil {
		return pkg
	}
	if pkg.License == "" {
		pkg.License = project.License
	}
	if pkg.Summary == "" {
		pkg.Summary = project.Description
	}
	if pkg.Homepage == "" {
		if homepage, err := url.Parse(project.Homepage); err == nil && homepage.Host != "" && homepage.User == nil &&
			(homepage.Scheme == "https" || homepage.Scheme == "http") {
			pkg.Homepage = homepage.String()
		}
	}
	if card := project.Scorecard; card != nil && card.Date != "" && card.OverallScore != nil &&
		*card.OverallScore >= 0 && *card.OverallScore <= 10 {
		pkg.Scorecard = &model.ProjectScorecard{Date: card.Date, OverallScore: *card.OverallScore}
	}
	return pkg
}

func (r *Resolver) getProjectJSON(ctx context.Context, path string, target any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.baseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", r.userAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := r.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("deps: project metadata request returned HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(target)
}
