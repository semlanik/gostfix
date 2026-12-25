package wizard

import "testing"

func TestMongoTag(t *testing.T) {
	rendered, err := RenderCompose(testOptions(t))
	if err != nil {
		t.Fatalf("RenderCompose: %v", err)
	}

	tests := []struct {
		name    string
		compose string
		want    string
	}{
		{name: "rendered", compose: string(rendered), want: "9.0"},
		{name: "digest", compose: "services:\n  mongo:\n    image: mongo:8@sha256:abc\n", want: "8"},
		{name: "registry port", compose: "services:\n  mongo:\n    image: registry:5000/mongo\n", want: ""},
		{name: "registry port with tag", compose: "services:\n  mongo:\n    image: registry:5000/mongo:8\n", want: "8"},
		{name: "no tag", compose: "services:\n  mongo:\n    image: mongo\n", want: ""},
		{name: "missing service", compose: "services:\n  other:\n    image: mongo:8\n", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MongoTag([]byte(tt.compose)); got != tt.want {
				t.Errorf("MongoTag() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRunsTag(t *testing.T) {
	for _, tt := range []struct {
		tag, version string
		want         bool
	}{
		{"8", "8.0.4", true},
		{"8", "8.2.1", true},
		{"8.2", "8.2.1", true},
		{"8.2", "8.3.0", false},
		{"8.2", "8.20.0", false},
		{"8.2.1", "8.2.1", true},
		{"8.2.1", "8.2.10", false},
		{"8.2-noble", "8.2.1", true},
		{"8.3.0", "8.3.0-rc1", true},
		{"8", "80.1.0", false},
		{"8.2", "8", false},
		{"latest", "8.2.1", false},
		{"", "8.2.1", false},
		{"8.2", "", false},
	} {
		if got := RunsTag(tt.tag, tt.version); got != tt.want {
			t.Errorf("RunsTag(%q, %q) = %v", tt.tag, tt.version, got)
		}
	}
}
