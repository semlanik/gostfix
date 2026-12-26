package wizard

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestNginxExample(t *testing.T) {
	tests := []struct {
		name    string
		address string
		cert    CertOptions
		want    []string
	}{
		{name: "direct access"},
		{
			name:    "letsencrypt",
			address: "127.0.0.1",
			cert:    CertOptions{Mode: CertLetsEncrypt, Name: "mail.example.com"},
			want: []string{
				`ssl_certificate "` + filepath.Join(LetsEncryptDir, "live", "mail.example.com", "fullchain.pem") + `";`,
				`ssl_certificate_key "` + filepath.Join(LetsEncryptDir, "live", "mail.example.com", "privkey.pem") + `";`,
				"proxy_pass https://127.0.0.1:65200;",
				"grpc_pass grpcs://127.0.0.1:65200;",
			},
		},
		{
			name:    "ipv6",
			address: "fd00::1",
			cert:    CertOptions{Mode: CertLetsEncrypt, Name: "mail.example.com"},
			want:    []string{"proxy_pass https://[fd00::1]:65200;", "grpc_pass grpcs://[fd00::1]:65200;"},
		},
		{
			name:    "own files",
			address: "127.0.0.1",
			cert:    CertOptions{Mode: CertFiles},
			want: []string{
				`ssl_certificate "` + filepath.Join("DATA", certFile) + `";`,
				`ssl_certificate_key "` + filepath.Join("DATA", keyFile) + `";`,
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			o := testOptions(t)
			o.WebAddress = test.address
			o.WebPort = 65200
			o.Cert = test.cert

			got := NginxExample(o)
			if test.address == "" {
				if got != "" {
					t.Fatalf("NginxExample() = %q, want empty", got)
				}
				return
			}

			want := test.want
			if test.name == "own files" {
				want = []string{
					`ssl_certificate "` + filepath.Join(o.DataDir, certFile) + `";`,
					`ssl_certificate_key "` + filepath.Join(o.DataDir, keyFile) + `";`,
				}
			}
			for _, s := range want {
				if !strings.Contains(got, s) {
					t.Errorf("NginxExample() missing %q:\n%s", s, got)
				}
			}
			for _, s := range []string{
				"server_name mail.example.com;",
				"proxy_set_header Host $host;",
				"listen 443 ssl http2;",
				"client_max_body_size 40m;",
				"location /gostfix.v1. {",
				"grpc_set_header Host $host;",
				"grpc_set_header X-Forwarded-Proto $scheme;",
				"grpc_read_timeout 5m;",
			} {
				if !strings.Contains(got, s) {
					t.Errorf("NginxExample() missing %q:\n%s", s, got)
				}
			}
			if strings.Contains(got, "Upgrade") {
				t.Errorf("there are no WebSockets anymore:\n%s", got)
			}
		})
	}
}
