package update

import "testing"

func TestValidateReleaseTag(t *testing.T) {
	tests := map[string]struct {
		tag     string
		wantErr bool
	}{
		"stable":           {tag: "v1.2.3"},
		"prerelease":       {tag: "v1.2.3-ci.7.abcdef0"},
		"missing v":        {tag: "1.2.3", wantErr: true},
		"missing patch":    {tag: "v1.2", wantErr: true},
		"path separator":   {tag: "v1.2.3/asset", wantErr: true},
		"query delimiter":  {tag: "v1.2.3?x=1", wantErr: true},
		"empty identifier": {tag: "v1.2.3-", wantErr: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			err := ValidateReleaseTag(tc.tag)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateReleaseTag(%q) error = %v, wantErr %v", tc.tag, err, tc.wantErr)
			}
		})
	}
}

func TestCompareReleaseTags(t *testing.T) {
	tests := map[string]struct {
		current        string
		target         string
		wantComparison int
		wantComparable bool
		wantErr        bool
	}{
		"equal":                         {current: "v1.2.3", target: "v1.2.3", wantComparable: true},
		"lower patch":                   {current: "v1.2.2", target: "v1.2.3", wantComparison: -1, wantComparable: true},
		"higher minor":                  {current: "v1.3.0", target: "v1.2.9", wantComparison: 1, wantComparable: true},
		"lower major":                   {current: "v1.9.9", target: "v2.0.0", wantComparison: -1, wantComparable: true},
		"numeric prerelease":            {current: "v1.2.3-ci.7", target: "v1.2.3-ci.10", wantComparison: -1, wantComparable: true},
		"numeric before nonnumeric":     {current: "v1.2.3-7", target: "v1.2.3-ci", wantComparison: -1, wantComparable: true},
		"lexical prerelease":            {current: "v1.2.3-alpha", target: "v1.2.3-beta", wantComparison: -1, wantComparable: true},
		"short prerelease first":        {current: "v1.2.3-ci", target: "v1.2.3-ci.1", wantComparison: -1, wantComparable: true},
		"final after prerelease":        {current: "v1.2.3", target: "v1.2.3-ci.10", wantComparison: 1, wantComparable: true},
		"malformed target":              {current: "v1.2.3", target: "1.2.4", wantErr: true},
		"development is not comparable": {current: "dev", target: "v1.2.3"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			comparison, comparable, err := CompareReleaseTags(tc.current, tc.target)
			if (err != nil) != tc.wantErr {
				t.Fatalf("CompareReleaseTags(%q, %q) error = %v, wantErr %v", tc.current, tc.target, err, tc.wantErr)
			}
			if comparison != tc.wantComparison {
				t.Errorf("CompareReleaseTags(%q, %q) comparison = %d, want %d", tc.current, tc.target, comparison, tc.wantComparison)
			}
			if comparable != tc.wantComparable {
				t.Errorf("CompareReleaseTags(%q, %q) comparable = %v, want %v", tc.current, tc.target, comparable, tc.wantComparable)
			}
		})
	}
}
