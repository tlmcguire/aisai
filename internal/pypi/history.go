package pypi

import (
	"context"
	"fmt"
	"net/url"
	"time"
)

// ReleaseTime is when a PyPI release was first uploaded and whether PyPI
// marks it as yanked. A release is yanked only when every file of it is.
type ReleaseTime struct {
	Published time.Time // zero when the index gave no upload time
	Yanked    bool
}

// ReleaseTimes returns the upload time of every release of a project. The
// time of a release is the earliest upload among its files, which is the
// moment it first became installable.
func (c *Client) ReleaseTimes(ctx context.Context, name string) (map[string]ReleaseTime, error) {
	if name == "" {
		return nil, fmt.Errorf("pypi: package name is required")
	}
	var resp releaseResponse
	if err := c.getJSON(ctx, "/pypi/"+url.PathEscape(name)+"/json", &resp); err != nil {
		return nil, err
	}
	out := make(map[string]ReleaseTime, len(resp.Releases))
	for version, files := range resp.Releases {
		rt := ReleaseTime{Yanked: len(files) > 0}
		for _, f := range files {
			if !f.Yanked {
				rt.Yanked = false
			}
			if t, err := time.Parse(time.RFC3339Nano, f.UploadTimeISO); err == nil {
				if rt.Published.IsZero() || t.Before(rt.Published) {
					rt.Published = t
				}
			}
		}
		out[version] = rt
	}
	return out, nil
}
