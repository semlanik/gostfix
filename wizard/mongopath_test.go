package wizard

import (
	"slices"
	"strings"
	"testing"
)

func TestMongoPath(t *testing.T) {
	tests := []struct {
		series  string
		want    []string
		wantErr bool
	}{
		{series: "7.0", want: []string{"8.0", "9.0"}},
		{series: "8.0", want: []string{"9.0"}},
		{series: "8.2", want: []string{"8.3", "9.0"}},
		{series: "8.3", want: []string{"9.0"}},
		{series: "9.0", want: nil},
		{series: "", wantErr: true},
		{series: "6.0", wantErr: true},
		{series: "8", wantErr: true},
		{series: "8.1", wantErr: true},
		{series: "9.5", wantErr: true},
		{series: "10.0", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.series, func(t *testing.T) {
			got, err := MongoPath(tc.series)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("MongoPath(%q) returned no error, want error", tc.series)
				}
				if !strings.Contains(err.Error(), `"`+tc.series+`"`) {
					t.Errorf("MongoPath(%q) error %q does not contain series in quotes", tc.series, err.Error())
				}
				if got != nil {
					t.Errorf("MongoPath(%q) = %v, want nil", tc.series, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("MongoPath(%q) returned error: %v", tc.series, err)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("MongoPath(%q) = %v, want %v", tc.series, got, tc.want)
			}
		})
	}
}

func TestMongoPathEnds(t *testing.T) {
	for series := range mongoSteps {
		t.Run(series, func(t *testing.T) {
			path, err := MongoPath(series)
			if err != nil {
				t.Fatalf("MongoPath(%q) returned error: %v", series, err)
			}
			if len(path) == 0 {
				t.Fatalf("MongoPath(%q) = %v, want non-empty path", series, path)
			}
			last := path[len(path)-1]
			if last != defaultMongoTag {
				t.Errorf("MongoPath(%q) last tag = %q, want %q", series, last, defaultMongoTag)
			}
			end, err := MongoPath(last)
			if err != nil {
				t.Fatalf("MongoPath(%q) returned error: %v", last, err)
			}
			if len(end) != 0 {
				t.Errorf("MongoPath(%q) = %v, want empty path", last, end)
			}
		})
	}
}

func TestMongoImageTag(t *testing.T) {
	tests := []struct {
		name  string
		image string
		want  string
		ok    bool
	}{
		{name: "plain", image: "mongo:8", want: "8", ok: true},
		{name: "plain minor", image: "mongo:8.3", want: "8.3", ok: true},
		{name: "plain 9.0", image: "mongo:9.0", want: "9.0", ok: true},
		{name: "plain suffix", image: "mongo:8.0.4-noble", want: "8.0.4-noble", ok: true},
		{name: "library", image: "library/mongo:8", want: "8", ok: true},
		{name: "library minor", image: "library/mongo:8.3", want: "8.3", ok: true},
		{name: "docker.io library", image: "docker.io/library/mongo:9.0", want: "9.0", ok: true},
		{name: "docker.io library suffix", image: "docker.io/library/mongo:8.0.4-noble", want: "8.0.4-noble", ok: true},
		{name: "digest", image: "mongo:8@sha256:abc"},
		{name: "other registry", image: "registry:5000/mongo:8"},
		{name: "other image", image: "percona/mongo:8"},
		{name: "variable", image: "mongo:${TAG}"},
		{name: "no tag", image: "mongo"},
		{name: "latest", image: "mongo:latest"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			compose := "services:\n  mongo:\n    image: " + tc.image + "\n"
			got, ok := MongoImageTag([]byte(compose))
			if ok != tc.ok {
				t.Fatalf("MongoImageTag(%q) ok = %v, want %v (tag %q)", tc.image, ok, tc.ok, got)
			}
			if got != tc.want {
				t.Errorf("MongoImageTag(%q) = %q, want %q", tc.image, got, tc.want)
			}
		})
	}

	t.Run("no such service", func(t *testing.T) {
		compose := "services:\n  other:\n    image: mongo:8\n"
		if got, ok := MongoImageTag([]byte(compose)); ok || got != "" {
			t.Errorf("MongoImageTag(no mongo service) = (%q, %v), want (\"\", false)", got, ok)
		}
	})

	t.Run("invalid YAML", func(t *testing.T) {
		if got, ok := MongoImageTag([]byte("services: [unclosed\n")); ok || got != "" {
			t.Errorf("MongoImageTag(invalid YAML) = (%q, %v), want (\"\", false)", got, ok)
		}
	})
}
