package wizard

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type composeService struct {
	Image       string            `yaml:"image"`
	PullPolicy  string            `yaml:"pull_policy"`
	Restart     string            `yaml:"restart"`
	Hostname    string            `yaml:"hostname"`
	Environment map[string]string `yaml:"environment"`
	ExtraHosts  []string          `yaml:"extra_hosts"`
	Ports       []string          `yaml:"ports"`
	Secrets     []string          `yaml:"secrets"`
	Entrypoint  []string          `yaml:"entrypoint"`
	Volumes     []struct {
		Type     string `yaml:"type"`
		Source   string `yaml:"source"`
		Target   string `yaml:"target"`
		ReadOnly bool   `yaml:"read_only"`
	} `yaml:"volumes"`
	DependsOn map[string]struct {
		Condition string `yaml:"condition"`
	} `yaml:"depends_on"`
	Healthcheck struct {
		Test        []string `yaml:"test"`
		Interval    string   `yaml:"interval"`
		Timeout     string   `yaml:"timeout"`
		Retries     int      `yaml:"retries"`
		StartPeriod string   `yaml:"start_period"`
	} `yaml:"healthcheck"`
}

// mounts returns the volumes as source:target[:ro].
func (s composeService) mounts() []string {
	var mounts []string
	for _, v := range s.Volumes {
		mount := v.Source + ":" + v.Target
		if v.ReadOnly {
			mount += ":ro"
		}
		if v.Type != "bind" {
			mount += " is not a bind mount"
		}
		mounts = append(mounts, mount)
	}
	slices.Sort(mounts)
	return mounts
}

type composeProject struct {
	Name     string                    `yaml:"name"`
	Services map[string]composeService `yaml:"services"`
	Secrets  map[string]struct {
		File string `yaml:"file"`
	} `yaml:"secrets"`
}

func renderProject(t *testing.T, o Options) (composeProject, string) {
	t.Helper()
	data, err := RenderCompose(o)
	if err != nil {
		t.Fatal(err)
	}
	var project composeProject
	if err := yaml.Unmarshal(data, &project); err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	for _, private := range []string{o.DataDir, o.SourceDir, o.Mongo.Password, o.User.Password} {
		if private != "" && strings.Contains(string(data), private) {
			t.Errorf("compose.yaml contains %q", private)
		}
	}
	return project, string(data)
}

func assertEqual(t *testing.T, what string, got, want any) {
	t.Helper()
	if g, w := fmt.Sprintf("%q", got), fmt.Sprintf("%q", want); g != w {
		t.Errorf("%s = %s, want %s", what, g, w)
	}
}

func TestRenderComposeContainerSelfSigned(t *testing.T) {
	o := testOptions(t)
	o.WebPort = 8443
	project, _ := renderProject(t, o)
	if len(project.Services) != 2 {
		t.Errorf("services: %v", project.Services)
	}

	gostfix := project.Services[serviceGostfix]
	assertEqual(t, "name", project.Name, "gostfix")
	assertEqual(t, "image", gostfix.Image, imageTag)
	assertEqual(t, "pull_policy", gostfix.PullPolicy, "never")
	assertEqual(t, "restart", gostfix.Restart, "unless-stopped")
	assertEqual(t, "hostname", gostfix.Hostname, "mail.example.com")
	assertEqual(t, "ports", gostfix.Ports, []string{"25:25", "587:587", "8443:65200"})
	assertEqual(t, "extra_hosts", gostfix.ExtraHosts, []string{"example.com:127.0.0.1"})
	assertEqual(t, "secrets", gostfix.Secrets, []string{"dbuser", "dbpassword"})
	assertEqual(t, "TLS_CERT", gostfix.Environment["TLS_CERT"], "/certs/fullchain.pem")
	assertEqual(t, "TLS_KEY", gostfix.Environment["TLS_KEY"], "/certs/privkey.pem")
	assertEqual(t, "depends_on", gostfix.DependsOn[serviceMongo].Condition, "service_healthy")
	assertEqual(t, "volumes", gostfix.mounts(), []string{
		"./certs:/certs:ro", "./config:/config:ro", "./mail:/postfix", "./queue:/var/spool/postfix",
	})

	mongo := project.Services[serviceMongo]
	assertEqual(t, "mongo image", mongo.Image, "mongo:9.0")
	assertEqual(t, "mongo restart", mongo.Restart, "unless-stopped")
	assertEqual(t, "mongo ports", mongo.Ports, []string(nil))
	assertEqual(t, "mongo volumes", mongo.mounts(), []string{"./db:/data/db"})
	assertEqual(t, "mongo secrets", mongo.Secrets, []string{"dbuser", "dbpassword"})
	assertEqual(t, "mongo user", mongo.Environment["MONGO_INITDB_ROOT_USERNAME_FILE"], "/run/secrets/dbuser")
	assertEqual(t, "mongo password", mongo.Environment["MONGO_INITDB_ROOT_PASSWORD_FILE"], "/run/secrets/dbpassword")
	// The temporary server of the first start listens on localhost only.
	assertEqual(t, "mongo healthcheck", mongo.Healthcheck.Test,
		[]string{"CMD", "mongosh", "--quiet", "--host", "mongo", "--eval", "db.adminCommand('ping').ok"})

	assertEqual(t, "mongo healthcheck timing",
		fmt.Sprint(mongo.Healthcheck.Interval, mongo.Healthcheck.Timeout, mongo.Healthcheck.Retries, mongo.Healthcheck.StartPeriod), "5s10s1230s")

	assertEqual(t, "user file", project.Secrets["dbuser"].File, "./secrets/container-dbuser")
	assertEqual(t, "password file", project.Secrets["dbpassword"].File, "./secrets/container-dbpassword")
}

func TestRenderComposeExternalFiles(t *testing.T) {
	o := testOptions(t)
	o.Mongo = MongoOptions{Mode: MongoExternal, Host: "db.example.com", Port: 27017, User: "root", Password: "very-secret"}
	o.Cert = CertOptions{Mode: CertFiles, CertFile: "/c.pem", KeyFile: "/k.pem"}
	project, _ := renderProject(t, o)
	if len(project.Services) != 1 {
		t.Errorf("services: %v", project.Services)
	}
	gostfix := project.Services[serviceGostfix]
	if len(gostfix.DependsOn) != 0 {
		t.Errorf("depends_on = %v", gostfix.DependsOn)
	}
	assertEqual(t, "extra_hosts", gostfix.ExtraHosts, []string{"example.com:127.0.0.1", "host.docker.internal:host-gateway"})
	assertEqual(t, "TLS_CERT", gostfix.Environment["TLS_CERT"], "/certs/fullchain.pem")
	assertEqual(t, "password file", project.Secrets["dbpassword"].File, "./secrets/external-dbpassword")
}

func TestRenderComposeLetsEncrypt(t *testing.T) {
	for staging, name := range map[bool]string{false: "mail.example.com", true: "mail.example.com-staging"} {
		o := testOptions(t)
		o.Cert = CertOptions{Mode: CertLetsEncrypt, Email: "admin@example.org", AgreeTOS: true, Staging: staging}
		project, text := renderProject(t, o)

		gostfix := project.Services[serviceGostfix]
		assertEqual(t, "TLS_CERT", gostfix.Environment["TLS_CERT"], "/etc/letsencrypt/live/"+name+"/fullchain.pem")
		assertEqual(t, "TLS_KEY", gostfix.Environment["TLS_KEY"], "/etc/letsencrypt/live/"+name+"/privkey.pem")
		assertEqual(t, "volumes", gostfix.mounts(), []string{
			"./config:/config:ro", "./letsencrypt:/etc/letsencrypt:ro", "./mail:/postfix", "./queue:/var/spool/postfix",
		})

		certbot := project.Services[serviceCertbot]
		assertEqual(t, "certbot image", certbot.Image, "certbot/certbot")
		assertEqual(t, "certbot restart", certbot.Restart, "unless-stopped")
		assertEqual(t, "certbot ports", certbot.Ports, []string{"80:80"})
		assertEqual(t, "certbot volumes", certbot.mounts(), []string{"./letsencrypt:/etc/letsencrypt"})
		if len(certbot.Entrypoint) != 3 || !strings.Contains(certbot.Entrypoint[2], "certbot renew") {
			t.Errorf("certbot entrypoint = %q", certbot.Entrypoint)
		}
		if !strings.Contains(text, "wait $$!") {
			t.Error("compose would interpolate $!")
		}
	}
}

func TestRenderComposeEscapesVariables(t *testing.T) {
	o := testOptions(t)
	o.Hostname, o.Domain = "a$HOME", "b${HOME}"
	o.Cert = CertOptions{Mode: CertLetsEncrypt}
	project, _ := renderProject(t, o)
	gostfix := project.Services[serviceGostfix]
	assertEqual(t, "hostname", gostfix.Hostname, "a$$HOME")
	assertEqual(t, "extra_hosts", gostfix.ExtraHosts, []string{"b$${HOME}:127.0.0.1"})
	assertEqual(t, "TLS_KEY", gostfix.Environment["TLS_KEY"], "/etc/letsencrypt/live/a$$HOME/privkey.pem")
}
