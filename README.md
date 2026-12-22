# gostfix

gostfix is simple go-based mail-manager for postfix with web interface

Supported features:

- ~Web admin interface~
- Web mail interface
- ~gRPC admin interface~
- ~POP3 inteface~
- ~IMAP interface~
- SASL authentication

# Prerequesties

gostfix only works on Linux-like operating systems

- go 1.26 or higher
- mongo 3.6 or higher
- protobuf 3.6.1 or higher
- nginx 1.18.0 or higher with websockets support

# Installation and setup

`gostfixwizard` sets up gostfix and postfix in one Docker container and keeps all data in a directory of your choice.
It needs Docker with Compose v2 and Go 1.26 or higher. Start it in the source directory:

```
go run ./gostfixwizard
```

It asks for

- the data directory: mail, database, certificates, postfix queue and configuration are stored there
- the mail domain, the host name of the server and the HTTPS port
- MongoDB: a separate container or the address of an existing server
- mailboxes: one per account or many per account
- the default user
- the certificate: Let's Encrypt, your own files or self-signed

Empty passwords are generated. Run it again with the same directory to change the settings.

| Flag | |
| --- | --- |
| `-no-start` | only write the files and print the commands that start the server |
| `-accessible` | plain prompts instead of full screen forms |
| `-source DIR` | gostfix source directory, if it isn't the current one |

Before you start:

- `mail.example.com` needs an A record and `example.com` an MX record that points to it
- ports 25, 587 and the HTTPS port must be free and reachable, for Let's Encrypt also port 80
- an existing MongoDB server on the same machine has to accept connections from the Docker network, not only from `127.0.0.1`

Manage users and mailboxes in the data directory, then restart gostfix, otherwise postfix doesn't know new addresses:

```
docker compose run --rm gostfix manage user add bob@example.com
docker compose run --rm gostfix manage email add bob@example.com info@example.com
docker compose restart gostfix
```

Back up the whole data directory. `secrets/` contains the MongoDB password and `certs/` or `letsencrypt/` the private key.

# Configuration

`mailbox_mode` in `main.ini` is `single` (one mailbox per account) or `multiple` (default). `tls_cert` and `tls_key` in the
section `[web]` turn on HTTPS, then no reverse proxy is needed.

# Nginx

Only needed if gostfix runs without `tls_cert`.

```
    listen 443 ssl;
    server_name mail.example.com;

    # Add proxy micro-web services
    location / {
        proxy_pass http://localhost:65200;
    }

    # Add web sockets proxy
    location ~ ^/m/[\d]+/notifierSubscribe$ {
        proxy_pass http://localhost:65200;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "Upgrade";
        proxy_set_header Host $host;
    }


    # SSL configuration
    ssl_certificate /path/to/cert.pem;
    ssl_certificate_key /path/to/privkey.pem;
```
