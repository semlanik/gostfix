package wizard

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// handWritten is like the installation of a server that was set up without the
// wizard: nginx and MongoDB run on the host, a firewall rule needs the subnet.
const handWritten = `# by hand
name: mail-server
services:
  gostfix:
    image: gostfix:34492d2b1a0b
    pull_policy: never
    restart: unless-stopped
    hostname: mail.example.com
    environment:
      TLS_CERT: /etc/letsencrypt/live/mail.example.com/fullchain.pem
      TLS_KEY: /etc/letsencrypt/live/mail.example.com/privkey.pem
    extra_hosts:
      - example.com:127.0.0.1
      - host.docker.internal:host-gateway
    ports:
      - "192.0.2.1:25:25"
      - "127.0.0.1:65200:65200"
    secrets: [dbuser, dbpassword]
    volumes:
      - ./config:/config:ro
      - ./mail:/postfix
      - ./queue:/var/spool/postfix
      - /etc/letsencrypt/live/mail.example.com:/etc/letsencrypt/live/mail.example.com:ro
      - /etc/letsencrypt/archive/mail.example.com:/etc/letsencrypt/archive/mail.example.com:ro
    logging:
      driver: json-file
      options: {max-size: 10m, max-file: "5"}
secrets:
  dbuser: {file: ./secrets/dbuser}
  dbpassword: {file: ./secrets/dbpassword}
networks:
  default:
    ipam:
      config: [{subnet: 172.28.65.0/24}]
`

// writeHandWritten makes a data directory with this compose.yaml.
func writeHandWritten(t *testing.T, compose string) string {
	t.Helper()
	dir := t.TempDir()
	o := testOptions(t)
	o.DataDir = dir
	o.Mongo = MongoOptions{Mode: MongoExternal, Host: "localhost", Port: 27017, User: "root", Password: "secret"}
	for _, name := range []string{"config", "secrets", "mail", "queue"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path string, data []byte) {
		if err := os.WriteFile(filepath.Join(dir, path), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range generatedFiles {
		data, err := f.render(o)
		if err != nil {
			t.Fatal(err)
		}
		write(f.path, data)
	}
	write("secrets/dbuser", []byte("root"))
	write("secrets/dbpassword", []byte("secret"))
	write("secrets/container-dbuser", []byte("root\n"))
	write("secrets/container-dbpassword", []byte("secret"))
	write(composeFile, []byte(compose))
	return dir
}

func adopt(t *testing.T, compose string) *Adoption {
	t.Helper()
	a, err := FindAdoption(writeHandWritten(t, compose))
	if err != nil || a == nil {
		t.Fatalf("FindAdoption = %v, %v", a, err)
	}
	return a
}

// sameYAML compares the content without order and notation.
func sameYAML(t *testing.T, got []byte, want string) {
	t.Helper()
	normal := func(data []byte) string {
		var v any
		if err := yaml.Unmarshal(data, &v); err != nil {
			t.Fatalf("%v\n%s", err, data)
		}
		out, _ := yaml.Marshal(v)
		return string(out)
	}
	if g, w := normal(got), normal([]byte(want)); g != w {
		t.Errorf("got\n%s\nwant\n%s", g, w)
	}
}

func TestAdoptServer(t *testing.T) {
	a := adopt(t, handWritten)
	if a.Project != "mail-server" || a.Image != "gostfix:34492d2b1a0b" || a.Conflict != "" {
		t.Errorf("adoption = %+v", a)
	}
	sameYAML(t, a.Override, `
services: {gostfix: {logging: {driver: json-file, options: {max-size: 10m, max-file: "5"}}}}
networks: {default: {ipam: {config: [{subnet: 172.28.65.0/24}]}}}
`)
	if got := strings.Join(a.Moved, ", "); got != "networks, logging of gostfix" {
		t.Errorf("moved = %q", got)
	}
}

func TestAdoptLeftovers(t *testing.T) {
	base := "services:\n  gostfix:\n    image: gostfix:1\n"
	for name, tt := range map[string]struct{ compose, want string }{
		"nothing": {base, ""},
		"other keys of the wizard": {base + `    build: .
    command: []
    entrypoint: [/entrypoint.sh]
    healthcheck: {disable: true}
    depends_on: [mongo, certbot]
  mongo: {image: "mongo:8", restart: always, volumes: ["./db:/data/db"], secrets: [dbuser]}
  certbot: {image: certbot/certbot}
version: "3"
`, ""},
		"environment as a list": {base + "    environment: [TLS_CERT=/a, TZ=UTC]\n", "services: {gostfix: {environment: [TZ=UTC]}}"},
		"environment":           {base + "    environment: {TLS_KEY: /a, TZ: UTC}\n", "services: {gostfix: {environment: {TZ: UTC}}}"},
		"ports": {base + `    ports: ["25:25", "192.0.2.2:25:25", {target: 65200, published: 443}, "8080:8080"]
`, `services: {gostfix: {ports: ["192.0.2.2:25:25", "8080:8080"]}}`},
		"mounts": {base + `    volumes:
      - {type: bind, source: ./config, target: /config}
      - ./certs:/certs
      - /etc/letsencrypt:/etc/letsencrypt
      - ./templates:/gostfix/data/templates
`, `services: {gostfix: {volumes: ["./templates:/gostfix/data/templates"]}}`},
		"hosts": {base + "    extra_hosts: {example.com: 127.0.0.1, host.docker.internal: host-gateway, other: 192.0.2.9}\n",
			"services: {gostfix: {extra_hosts: {other: 192.0.2.9}}}"},
		"dependency": {base + "    depends_on: {mongo: {condition: service_healthy}, redis: {condition: service_started}}\n  redis: {image: redis}\n",
			"services: {gostfix: {depends_on: {redis: {condition: service_started}}}, redis: {image: redis}}"},
		"secrets": {base + "    secrets: [dbuser, {source: dbpassword}, relay]\nsecrets: {dbuser: {file: ./a}, relay: {file: ./b}}\n",
			"services: {gostfix: {secrets: [relay]}}\nsecrets: {relay: {file: ./b}}"},
		"mongo": {base + "  mongo: {image: \"mongo:8\", command: [--wiredTigerCacheSizeGB, \"1\"]}\n",
			"services: {mongo: {command: [--wiredTigerCacheSizeGB, \"1\"]}}"},
	} {
		t.Run(name, func(t *testing.T) {
			a := adopt(t, tt.compose)
			if a.Conflict != "" {
				t.Errorf("conflict: %s", a.Conflict)
			}
			if tt.want == "" {
				if a.Override != nil || a.Moved != nil {
					t.Errorf("moved %q:\n%s", a.Moved, a.Override)
				}
				return
			}
			sameYAML(t, a.Override, tt.want)
		})
	}
}

func TestAdoptOtherDirectories(t *testing.T) {
	for _, volume := range []string{"/home/vmail:/postfix", "maildata:/postfix", "/etc/gostfix:/config", "/var/spool/postfix:/var/spool/postfix"} {
		a := adopt(t, "services:\n  gostfix:\n    image: gostfix:1\n    volumes: [\""+volume+"\"]\n")
		if source, _, _ := strings.Cut(volume, ":"); !strings.Contains(a.Conflict, source) {
			t.Errorf("%s: conflict = %q", volume, a.Conflict)
		}
	}
	dir := writeHandWritten(t, "")
	compose := "services:\n  gostfix:\n    image: gostfix:1\n    volumes: [\"" + dir + "/mail:/postfix\"]\n"
	if err := os.WriteFile(filepath.Join(dir, composeFile), []byte(compose), 0600); err != nil {
		t.Fatal(err)
	}
	if a, err := FindAdoption(dir); err != nil || a == nil || a.Conflict != "" {
		t.Errorf("the absolute path of the same directory: %+v, %v", a, err)
	}
}

func TestAdoptDatabaseCredentials(t *testing.T) {
	for path, content := range map[string]string{"secrets/container-dbuser": "admin", "secrets/container-dbpassword": ""} {
		dir := writeHandWritten(t, "services: {gostfix: {image: \"gostfix:1\"}, mongo: {image: \"mongo:8\"}}\n")
		writeTestFile(t, filepath.Join(dir, path), content)
		if a, err := FindAdoption(dir); err != nil || !strings.Contains(a.Conflict, path) {
			t.Errorf("%s: %+v, %v", path, a, err)
		}
	}
}

func TestAdoptOverrideFile(t *testing.T) {
	dir := writeHandWritten(t, handWritten)
	a, err := FindAdoption(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, overrideFile)
	if err := os.WriteFile(path, a.Override, 0600); err != nil {
		t.Fatal(err)
	}
	if a, err := FindAdoption(dir); err != nil || a.Conflict != "" {
		t.Errorf("the same content isn't a conflict: %+v, %v", a, err)
	}
	if err := os.WriteFile(path, []byte("services: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if a, err := FindAdoption(dir); err != nil || !strings.Contains(a.Conflict, overrideFile) {
		t.Errorf("adoption = %+v, %v", a, err)
	}
}

func TestAdoptOnlyHandWritten(t *testing.T) {
	none := func(t *testing.T, dir string) {
		t.Helper()
		if a, err := FindAdoption(dir); a != nil || err != nil {
			t.Errorf("FindAdoption = %+v, %v", a, err)
		}
	}
	none(t, t.TempDir())
	none(t, writeHandWritten(t, "services: {web: {image: nginx}}\n"))
	own, err := RenderCompose(testOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	none(t, writeHandWritten(t, string(own)))

	// Changed by hand after the wizard: a normal installation.
	dir := writeHandWritten(t, handWritten)
	o := testOptions(t)
	if err := SaveState(dir, o); err != nil {
		t.Fatal(err)
	}
	none(t, dir)

	// The take-over was interrupted.
	backup := writeHandWritten(t, handWritten)
	o.Attempt = &Recovery{Backup: backup}
	if err := SaveState(dir, o); err != nil {
		t.Fatal(err)
	}
	if a, err := FindAdoption(dir); err != nil || a == nil {
		t.Errorf("FindAdoption = %v, %v", a, err)
	}
	if err := SaveState(backup, o); err != nil { // an update of the wizard was
		t.Fatal(err)
	}
	none(t, dir)
}
