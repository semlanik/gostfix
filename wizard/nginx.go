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

	return fmt.Sprintf(`server {
    listen 443 ssl;
    server_name %s;
    ssl_certificate "%s";
    ssl_certificate_key "%s";
    client_max_body_size 30m;

    location / {
        proxy_pass https://%s;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_read_timeout 1h;
    }
}
`, o.Hostname, cert, key, address)
}
