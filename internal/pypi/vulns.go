package pypi

import (
	"context"
	"fmt"
	"net/url"
)

// Vulnerability is one record PyPI attaches to a release. The records come
// from the PyPI Advisory Database and are per version, so they name exactly
// the releases they affect rather than a range.
type Vulnerability struct {
	ID        string
	Aliases   []string
	Summary   string
	Link      string
	FixedIn   []string
	Withdrawn bool
}

type releaseVulnerability struct {
	ID        string   `json:"id"`
	Aliases   []string `json:"aliases"`
	Summary   string   `json:"summary"`
	Details   string   `json:"details"`
	Link      string   `json:"link"`
	FixedIn   []string `json:"fixed_in"`
	Withdrawn string   `json:"withdrawn"`
}

// VersionVulnerabilities returns the vulnerabilities PyPI records against one
// release. A release with none returns an empty list, which is a claim the
// caller can check: the field was present and empty.
func (c *Client) VersionVulnerabilities(ctx context.Context, name, version string) ([]Vulnerability, error) {
	if name == "" || version == "" {
		return nil, fmt.Errorf("pypi: name and version are required")
	}
	var resp struct {
		Vulnerabilities []releaseVulnerability `json:"vulnerabilities"`
	}
	endpoint := "/pypi/" + url.PathEscape(name) + "/" + url.PathEscape(version) + "/json"
	if err := c.getJSON(ctx, endpoint, &resp); err != nil {
		return nil, err
	}
	out := make([]Vulnerability, 0, len(resp.Vulnerabilities))
	for _, v := range resp.Vulnerabilities {
		summary := v.Summary
		if summary == "" {
			summary = v.Details
		}
		out = append(out, Vulnerability{
			ID:        v.ID,
			Aliases:   v.Aliases,
			Summary:   summary,
			Link:      v.Link,
			FixedIn:   v.FixedIn,
			Withdrawn: v.Withdrawn != "",
		})
	}
	return out, nil
}
