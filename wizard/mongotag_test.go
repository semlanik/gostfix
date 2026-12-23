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

func TestSameMajor(t *testing.T) {
	tests := []struct {
		name string
		a, b string
		want bool
	}{
		{name: "same major", a: "8", b: "8.0.4-noble", want: true},
		{name: "different major", a: "8", b: "80", want: false},
		{name: "unknown", a: "latest", b: "latest", want: false},
		{name: "empty", a: "", b: "8", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SameMajor(tt.a, tt.b); got != tt.want {
				t.Errorf("SameMajor(%q, %q) = %v, want %v", tt.a, tt.b, got, tt.want)
			}
		})
	}
}
