package deps

import "testing"

func TestHighestCargoVersion(t *testing.T) {
	tests := []struct {
		versions []string
		req      string
		want     string
	}{
		// Caret (default)
		{[]string{"1.2.3", "1.5.0", "2.0.0"}, "1.2.3", "1.5.0"},
		{[]string{"1.2.3", "1.5.0", "2.0.0"}, "^1.2.3", "1.5.0"},
		{[]string{"0.2.3", "0.2.9", "0.3.0"}, "^0.2.3", "0.2.9"},
		{[]string{"0.0.3", "0.0.4", "0.1.0"}, "^0.0.3", "0.0.3"},
		// Tilde
		{[]string{"1.2.3", "1.2.9", "1.3.0"}, "~1.2.3", "1.2.9"},
		{[]string{"1.2.0", "1.2.5", "1.3.0"}, "~1.2", "1.2.5"},
		{[]string{"1.0.0", "1.9.9", "2.0.0"}, "~1", "1.9.9"},
		// Exact
		{[]string{"1.2.3", "1.2.4"}, "=1.2.3", "1.2.3"},
		{[]string{"1.2.3", "1.2.4"}, "=1.2.4", "1.2.4"},
		// Comparison
		{[]string{"1.0.0", "1.5.0", "2.0.0"}, ">=1.0.0", "2.0.0"},
		{[]string{"1.0.0", "1.5.0", "2.0.0"}, ">1.0.0", "2.0.0"},
		{[]string{"1.0.0", "1.5.0", "2.0.0"}, "<=1.5.0", "1.5.0"},
		{[]string{"1.0.0", "1.5.0", "2.0.0"}, "<2.0.0", "1.5.0"},
		// Prefix
		{[]string{"1.2.0", "1.2.5", "1.3.0"}, "1.2", "1.2.5"},
		{[]string{"1.0.0", "1.5.0", "2.0.0"}, "1", "1.5.0"},
		// No match
		{[]string{"1.0.0", "2.0.0"}, "3.0.0", ""},
		{[]string{}, "^1.0.0", ""},
		// Pre-release: only matches if requirement has explicit pre-release
		{[]string{"1.0.0-alpha", "1.0.0"}, "^1.0.0-alpha", "1.0.0"},
		{[]string{"1.0.0-alpha", "1.0.0"}, "^1.0.0", "1.0.0"},
		{[]string{"1.0.0-alpha"}, "^1.0.0", ""},
		{[]string{"1.0.0-alpha", "1.0.0-beta"}, "^1.0.0-alpha", "1.0.0-beta"},
	}

	for _, tt := range tests {
		t.Run(tt.req, func(t *testing.T) {
			got := HighestCargoVersion(tt.versions, tt.req)
			if got != tt.want {
				t.Errorf("HighestCargoVersion(%v, %q) = %q, want %q",
					tt.versions, tt.req, got, tt.want)
			}
		})
	}
}
