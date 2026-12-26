package wizard

import (
	"fmt"
	"net"
	"path/filepath"
	"strconv"
)

// NginxExample returns a server block for nginx, "" if users connect directly.
func NginxExample(o Options) string {
	if o.WebAddress == "" {
		return ""
	}

	cert, key := filepath.Join(o.DataDir, certFile), filepath.Join(o.DataDir, keyFile)
	if o.Cert.Mode == CertLetsEncrypt {
		cert = filepath.Join(LetsEncryptDir, "live", o.Cert.Name, "fullchain.pem")
		key = filepath.Join(LetsEncryptDir, "live", o.Cert.Name, "privkey.pem")
	}
	address := net.JoinHostPort(o.WebAddress, strconv.Itoa(o.WebPort))

	// nginx 1.18 doesn't know "http2 on".
	return fmt.Sprintf(`server {
    listen 443 ssl http2;
    server_name %s;
    ssl_certificate "%s";
    ssl_certificate_key "%s";
    client_max_body_size 40m;

    location / {
        proxy_pass https://%s;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
    }

    location /gostfix.v1. {
        grpc_pass grpcs://%s;
        grpc_set_header Host $host;
        grpc_set_header X-Forwarded-Proto $scheme;
        grpc_read_timeout 5m;
    }
}
`, o.Hostname, cert, key, address, address)
}
