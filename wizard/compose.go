package wizard

import (
	"fmt"
	"strings"

	"go.yaml.in/yaml/v3"
)

// defaultMongoTag is the MongoDB of new installations. It isn't 9, because that
// tag moves on to releases that MongoPath doesn't know.
const defaultMongoTag = "9.0"

type composeDoc struct {
	Name     string                   `yaml:"name"`
	Services map[string]serviceDoc    `yaml:"services"`
	Secrets  map[string]secretFileDoc `yaml:"secrets"`
}

type secretFileDoc struct {
	File string `yaml:"file"`
}

type serviceDoc struct {
	Image       string                  `yaml:"image"`
	PullPolicy  string                  `yaml:"pull_policy,omitempty"`
	Restart     string                  `yaml:"restart"`
	Hostname    string                  `yaml:"hostname,omitempty"`
	Entrypoint  []string                `yaml:"entrypoint,omitempty"`
	Environment map[string]string       `yaml:"environment,omitempty"`
	ExtraHosts  []string                `yaml:"extra_hosts,omitempty"`
	Ports       []string                `yaml:"ports,omitempty"`
	Secrets     []string                `yaml:"secrets,omitempty"`
	Volumes     []volumeDoc             `yaml:"volumes"`
	DependsOn   map[string]conditionDoc `yaml:"depends_on,omitempty"`
	Healthcheck *healthcheckDoc         `yaml:"healthcheck,omitempty"`
}

type volumeDoc struct {
	Type     string `yaml:"type"`
	Source   string `yaml:"source"`
	Target   string `yaml:"target"`
	ReadOnly bool   `yaml:"read_only,omitempty"`
}

type conditionDoc struct {
	Condition string `yaml:"condition"`
}

type healthcheckDoc struct {
	Test        []string `yaml:"test,flow"`
	Interval    string   `yaml:"interval"`
	Timeout     string   `yaml:"timeout"`
	Retries     int      `yaml:"retries"`
	StartPeriod string   `yaml:"start_period"`
}

func bind(source, target string, readOnly bool) volumeDoc {
	return volumeDoc{Type: "bind", Source: source, Target: target, ReadOnly: readOnly}
}

// literal protects a value from the variable interpolation of compose.
func literal(s string) string { return strings.ReplaceAll(s, "$", "$$") }

// RenderCompose returns compose.yaml. Its paths are relative, so the data
// directory can be moved.
func RenderCompose(o Options) ([]byte, error) {
	const restart = "unless-stopped"
	secrets := []string{"dbuser", "dbpassword"}

	certDir, certs := "/certs", bind("./certs", "/certs", true)
	if o.Cert.Mode == CertLetsEncrypt {
		// The live directory has links to ../../archive, mount everything.
		certDir = "/etc/letsencrypt/live/" + literal(o.certName())
		certs = bind("./letsencrypt", "/etc/letsencrypt", true)
	}

	gostfix := serviceDoc{
		Image:      imageTag,
		PullPolicy: "never",
		Restart:    restart,
		Hostname:   literal(o.Hostname),
		Environment: map[string]string{
			"TLS_CERT": certDir + "/fullchain.pem",
			"TLS_KEY":  certDir + "/privkey.pem",
		},
		// The web interface submits mail to the domain, that is this container.
		ExtraHosts: []string{literal(o.Domain) + ":127.0.0.1"},
		Ports:      []string{"25:25", "587:587", fmt.Sprintf("%d:65200", o.WebPort)},
		Secrets:    secrets,
		Volumes: []volumeDoc{
			bind("./config", "/config", true),
			bind("./mail", "/postfix", false),
			bind("./queue", "/var/spool/postfix", false),
			certs,
		},
	}
	services := map[string]serviceDoc{}
	mongoTag := o.MongoTag
	if mongoTag == "" {
		mongoTag = defaultMongoTag
	}

	if o.Mongo.Mode == MongoContainer {
		gostfix.DependsOn = map[string]conditionDoc{serviceMongo: {Condition: "service_healthy"}}
		services[serviceMongo] = serviceDoc{
			Image:   "mongo:" + literal(mongoTag),
			Restart: restart,
			Environment: map[string]string{
				"MONGO_INITDB_ROOT_USERNAME_FILE": "/run/secrets/dbuser",
				"MONGO_INITDB_ROOT_PASSWORD_FILE": "/run/secrets/dbpassword",
			},
			Secrets: secrets,
			Volumes: []volumeDoc{bind("./db", "/data/db", false)},
			Healthcheck: &healthcheckDoc{
				// The first start runs a temporary server on localhost to create the
				// user. The service name reaches only the final one.
				Test:     []string{"CMD", "mongosh", "--quiet", "--host", serviceMongo, "--eval", "db.adminCommand('ping').ok"},
				Interval: "5s", Timeout: "10s", Retries: 12, StartPeriod: "30s",
			},
		}
	} else {
		gostfix.ExtraHosts = append(gostfix.ExtraHosts, dockerHost+":host-gateway")
	}

	if o.Cert.Mode == CertLetsEncrypt {
		services[serviceCertbot] = serviceDoc{
			Image:      "certbot/certbot",
			Restart:    restart,
			Entrypoint: []string{"/bin/sh", "-c", "trap exit TERM; while :; do certbot renew --quiet; sleep 12h & wait " + literal("$!") + "; done"},
			Ports:      []string{"80:80"},
			Volumes:    []volumeDoc{bind("./letsencrypt", "/etc/letsencrypt", false)},
		}
	}
	services[serviceGostfix] = gostfix

	user, password := o.secretFiles()
	return yaml.Marshal(composeDoc{
		Name:     projectName,
		Services: services,
		Secrets:  map[string]secretFileDoc{"dbuser": {"./" + user}, "dbpassword": {"./" + password}},
	})
}
