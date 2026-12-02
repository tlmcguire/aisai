package deps

import "testing"

func TestMatchSemverRange(t *testing.T) {
	tests := []struct {
		rangeStr string
		version  string
		distTags map[string]string
		want     bool
	}{
		// Exact
		{"1.2.3", "1.2.3", nil, true},
		{"1.2.3", "1.2.4", nil, false},
		{"1.2.3", "2.0.0", nil, false},
		// Caret
		{"^1.2.3", "1.2.3", nil, true},
		{"^1.2.3", "1.9.9", nil, true},
		{"^1.2.3", "2.0.0", nil, false},
		{"^0.2.3", "0.2.9", nil, true},
		{"^0.2.3", "0.3.0", nil, false},
		{"^0.0.3", "0.0.3", nil, true},
		{"^0.0.3", "0.0.4", nil, false},
		// Tilde
		{"~1.2.3", "1.2.3", nil, true},
		{"~1.2.3", "1.2.9", nil, true},
		{"~1.2.3", "1.3.0", nil, false},
		{"~1.2", "1.2.5", nil, true},
		{"~1", "1.9.9", nil, true},
		{"~1", "2.0.0", nil, false},
		// Comparison
		{">=1.0.0", "1.0.0", nil, true},
		{">=1.0.0", "0.9.9", nil, false},
		{">=1.0.0", "2.0.0", nil, true},
		{"<=1.0.0", "1.0.0", nil, true},
		{"<=1.0.0", "1.0.1", nil, false},
		{">1.0.0", "1.0.0", nil, false},
		{">1.0.0", "1.0.1", nil, true},
		{"<1.0.0", "0.9.9", nil, true},
		{"<1.0.0", "1.0.0", nil, false},
		{"=1.2.3", "1.2.3", nil, true},
		{"=1.2.3", "1.2.4", nil, false},
		// X-ranges
		{"*", "1.2.3", nil, true},
		{"*", "0.0.1", nil, true},
		{"1.x", "1.5.9", nil, true},
		{"1.x", "2.0.0", nil, false},
		{"1.2.*", "1.2.9", nil, true},
		{"1.2.*", "1.3.0", nil, false},
		{"1", "1.9.9", nil, true},
		{"1", "2.0.0", nil, false},
		{"1.2", "1.2.5", nil, true},
		{"1.2", "1.3.0", nil, false},
		// Alternation
		{"1.0.0 || 2.0.0", "1.0.0", nil, true},
		{"1.0.0 || 2.0.0", "2.0.0", nil, true},
		{"1.0.0 || 2.0.0", "1.5.0", nil, false},
		{"^1.0.0 || ^3.0.0", "3.1.0", nil, true},
		{"^1.0.0 || ^3.0.0", "2.0.0", nil, false},
		// Pre-release ordering
		{"1.0.0-alpha", "1.0.0-alpha", nil, true},
		{"^1.0.0-alpha", "1.0.0-alpha", nil, true},
		{"^1.0.0-alpha", "1.0.0", nil, true},
		{"^1.0.0-alpha", "1.0.0-alpha.1", nil, true},
		{"^1.0.0", "1.0.0-alpha", nil, false}, // no pre-release in range
		{"~1.0.0", "1.0.0-beta", nil, false},
		// Dist-tags
		{"latest", "1.2.3", map[string]string{"latest": "1.2.3"}, true},
		{"latest", "1.2.4", map[string]string{"latest": "1.2.3"}, false},
		{"beta", "0.5.0", map[string]string{"beta": "0.5.0"}, true},
		{"unknown", "1.0.0", map[string]string{"latest": "1.2.3"}, false},
	}

	for _, tt := range tests {
		t.Run(tt.rangeStr+"_"+tt.version, func(t *testing.T) {
			got := MatchSemverRange(tt.rangeStr, tt.version, tt.distTags)
			if got != tt.want {
				t.Errorf("MatchSemverRange(%q, %q) = %v, want %v",
					tt.rangeStr, tt.version, got, tt.want)
			}
		})
	}
}

func TestHighestSemver(t *testing.T) {
	tests := []struct {
		versions []string
		rangeStr string
		distTags map[string]string
		want     string
	}{
		// Exact
		{[]string{"1.2.3", "1.2.4", "2.0.0"}, "1.2.3", nil, "1.2.3"},
		// Caret
		{[]string{"1.2.3", "1.5.0", "2.0.0"}, "^1.2.3", nil, "1.5.0"},
		{[]string{"0.2.3", "0.2.9", "0.3.0"}, "^0.2.3", nil, "0.2.9"},
		// Tilde
		{[]string{"1.2.3", "1.2.9", "1.3.0"}, "~1.2.3", nil, "1.2.9"},
		// Comparison
		{[]string{"1.0.0", "1.5.0", "2.0.0"}, ">=1.0.0", nil, "2.0.0"},
		{[]string{"1.0.0", "1.5.0", "2.0.0"}, "<2.0.0", nil, "1.5.0"},
		// X-ranges
		{[]string{"1.0.0", "1.5.0", "2.0.0"}, "1.x", nil, "1.5.0"},
		{[]string{"1.2.0", "1.2.5", "1.3.0"}, "1.2.*", nil, "1.2.5"},
		// No match
		{[]string{"1.0.0", "2.0.0"}, "3.0.0", nil, ""},
		{[]string{}, "^1.0.0", nil, ""},
		// Pre-release: only match if range includes pre-release
		{[]string{"1.0.0-alpha", "1.0.0"}, "^1.0.0-alpha", nil, "1.0.0"},
		{[]string{"1.0.0-alpha", "1.0.0"}, "^1.0.0", nil, "1.0.0"},
		{[]string{"1.0.0-alpha"}, "^1.0.0", nil, ""},
		{[]string{"1.0.0-alpha", "1.0.0-beta"}, "^1.0.0-alpha", nil, "1.0.0-beta"},
		// Dist-tag
		{[]string{"1.2.3", "1.2.4"}, "latest", map[string]string{"latest": "1.2.3"}, "1.2.3"},
		{[]string{"1.2.3", "1.2.4"}, "latest", map[string]string{"latest": "2.0.0"}, "2.0.0"},
		{[]string{"1.2.3"}, "unknown", map[string]string{"latest": "1.2.3"}, ""},
	}

	for _, tt := range tests {
		t.Run(tt.rangeStr, func(t *testing.T) {
			got := HighestSemver(tt.versions, tt.rangeStr, tt.distTags)
			if got != tt.want {
				t.Errorf("HighestSemver(%v, %q) = %q, want %q",
					tt.versions, tt.rangeStr, got, tt.want)
			}
		})
	}
}
