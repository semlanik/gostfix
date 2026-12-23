package wizard

import (
	"bytes"
	"testing"
)

func TestSetMongoTag(t *testing.T) {
	tests := []struct {
		name  string
		input string
		tag   string
		want  string
	}{
		{
			name:  "plain",
			input: "services:\n  mongo:\n    image: mongo:8\n",
			tag:   "8.3",
			want:  "services:\n  mongo:\n    image: mongo:8.3\n",
		},
		{
			name:  "double quotes",
			input: "services:\n  mongo:\n    image: \"mongo:8\"\n",
			tag:   "8.3",
			want:  "services:\n  mongo:\n    image: \"mongo:8.3\"\n",
		},
		{
			name:  "single quotes",
			input: "services:\n  mongo:\n    image: 'mongo:8'\n",
			tag:   "8.3",
			want:  "services:\n  mongo:\n    image: 'mongo:8.3'\n",
		},
		{
			name:  "comment behind value and comment line before",
			input: "services:\n  mongo:\n    # image: mongo:8\n    image: mongo:8 # keep me\n",
			tag:   "8.3",
			want:  "services:\n  mongo:\n    # image: mongo:8\n    image: mongo:8.3 # keep me\n",
		},
		{
			name:  "CRLF",
			input: "services:\r\n  mongo:\r\n    image: mongo:8\r\n",
			tag:   "8.3",
			want:  "services:\r\n  mongo:\r\n    image: mongo:8.3\r\n",
		},
		{
			name:  "no newline at end",
			input: "services:\n  mongo:\n    image: mongo:8",
			tag:   "8.3",
			want:  "services:\n  mongo:\n    image: mongo:8.3",
		},
		{
			name:  "image first key",
			input: "services:\n  mongo:\n    image: mongo:8\n    restart: always\n",
			tag:   "8.3",
			want:  "services:\n  mongo:\n    image: mongo:8.3\n    restart: always\n",
		},
		{
			name:  "image last key",
			input: "services:\n  mongo:\n    restart: always\n    image: mongo:8\n",
			tag:   "8.3",
			want:  "services:\n  mongo:\n    restart: always\n    image: mongo:8.3\n",
		},
		{
			name:  "docker.io prefix",
			input: "services:\n  mongo:\n    image: docker.io/library/mongo:8\n",
			tag:   "8.3",
			want:  "services:\n  mongo:\n    image: docker.io/library/mongo:8.3\n",
		},
		{
			name:  "library prefix",
			input: "services:\n  mongo:\n    image: library/mongo:8\n",
			tag:   "8.3",
			want:  "services:\n  mongo:\n    image: library/mongo:8.3\n",
		},
		{
			name:  "shorter to longer",
			input: "services:\n  mongo:\n    image: mongo:8\n",
			tag:   "8.3",
			want:  "services:\n  mongo:\n    image: mongo:8.3\n",
		},
		{
			name:  "longer to shorter",
			input: "services:\n  mongo:\n    image: mongo:8.0.4-noble\n",
			tag:   "9.0",
			want:  "services:\n  mongo:\n    image: mongo:9.0\n",
		},
		{
			name:  "other service before",
			input: "services:\n  other:\n    image: mongo:8\n  mongo:\n    image: mongo:8\n",
			tag:   "8.3",
			want:  "services:\n  other:\n    image: mongo:8\n  mongo:\n    image: mongo:8.3\n",
		},
		{
			name:  "other service after",
			input: "services:\n  mongo:\n    image: mongo:8\n  other:\n    image: mongo:8\n",
			tag:   "8.3",
			want:  "services:\n  mongo:\n    image: mongo:8.3\n  other:\n    image: mongo:8\n",
		},
		{
			name:  "flow mapping",
			input: "services: {mongo: {image: \"mongo:8\"}, other: {image: x}}\n",
			tag:   "8.3",
			want:  "services: {mongo: {image: \"mongo:8.3\"}, other: {image: x}}\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			input := []byte(tc.input)
			orig := append([]byte(nil), input...)
			got, err := SetMongoTag(input, tc.tag)
			if err != nil {
				t.Fatalf("SetMongoTag(%q, %q) error: %v", tc.input, tc.tag, err)
			}
			if string(got) != tc.want {
				t.Errorf("SetMongoTag(%q, %q) = %q, want %q", tc.input, tc.tag, got, tc.want)
			}
			if !bytes.Equal(input, orig) {
				t.Errorf("input modified: got %q, want %q", input, orig)
			}
		})
	}
}

func TestSetMongoTagErrors(t *testing.T) {
	tests := []struct {
		name  string
		input string
		tag   string
	}{
		{
			name:  "invalid YAML",
			input: "services: [unclosed\n",
			tag:   "8.3",
		},
		{
			name:  "no service mongo",
			input: "services:\n  other:\n    image: mongo:8\n",
			tag:   "8.3",
		},
		{
			name:  "no image",
			input: "services:\n  mongo:\n    restart: always\n",
			tag:   "8.3",
		},
		{
			name:  "image not mongo",
			input: "services:\n  mongo:\n    image: redis:7\n",
			tag:   "8.3",
		},
		{
			name:  "image without tag",
			input: "services:\n  mongo:\n    image: mongo\n",
			tag:   "8.3",
		},
		{
			name:  "image alias",
			input: "x: &i mongo:8\nservices:\n  mongo:\n    image: *i\n",
			tag:   "8.3",
		},
		{
			name:  "service alias",
			input: "x: &s\n  image: mongo:8\nservices:\n  mongo: *s\n",
			tag:   "8.3",
		},
		{
			name:  "services alias",
			input: "x: &sv\n  mongo:\n    image: mongo:8\nservices: *sv\n",
			tag:   "8.3",
		},
		{
			name:  "block scalar",
			input: "services:\n  mongo:\n    image: |-\n      mongo:8\n",
			tag:   "8.3",
		},
		{
			name:  "block scalar folded",
			input: "services:\n  mongo:\n    image: >\n      mongo:8\n",
			tag:   "8.3",
		},
		{
			name:  "merge key",
			input: "x: &b\n  image: mongo:8\nservices:\n  mongo:\n    <<: *b\n    restart: always\n",
			tag:   "8.3",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := SetMongoTag([]byte(tc.input), tc.tag)
			if err == nil {
				t.Errorf("SetMongoTag(%q, %q) error = nil, want non-nil", tc.input, tc.tag)
			}
			if got != nil {
				t.Errorf("SetMongoTag(%q, %q) = %q, want nil", tc.input, tc.tag, got)
			}
		})
	}
}
