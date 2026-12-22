package wizard

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
	"gostfix/config"
)

func editService(doc *composeDoc, name string, edit func(*serviceDoc)) {
	s := doc.Services[name]
	edit(&s)
	doc.Services[name] = s
}

func TestCheckServiceConfig(t *testing.T) {
	o := testOptions(t)
	want, err := RenderServiceConfig(o)
	if err != nil {
		t.Fatal(err)
	}
	var base config.ServiceConfig
	if err := json.Unmarshal(want, &base); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		change  func(*config.ServiceConfig)
		wantErr bool
	}{
		{"same", func(*config.ServiceConfig) {}, false},
		{"other database", func(c *config.ServiceConfig) { c.Databases["other"] = c.Databases["gostfix"] }, false},
		{"missing database", func(c *config.ServiceConfig) { delete(c.Databases, "gostfix") }, true},
		{"type", func(c *config.ServiceConfig) { d := c.Databases["gostfix"]; d.Type += "x"; c.Databases["gostfix"] = d }, true},
		{"internal host", func(c *config.ServiceConfig) {
			d := c.Databases["gostfix"]
			d.Internal.Host += "x"
			c.Databases["gostfix"] = d
		}, true},
		{"external address in use", func(c *config.ServiceConfig) {
			d := c.Databases["gostfix"]
			d.External.Host += "x"
			c.Databases["gostfix"] = d
			c.UseExternalConfig = true
		}, true},
		{"external address not in use", func(c *config.ServiceConfig) {
			d := c.Databases["gostfix"]
			d.External.Host += "x"
			c.Databases["gostfix"] = d
		}, false},
		{"internal port", func(c *config.ServiceConfig) {
			d := c.Databases["gostfix"]
			d.Internal.Port++
			c.Databases["gostfix"] = d
		}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got config.ServiceConfig
			if err := json.Unmarshal(want, &got); err != nil {
				t.Fatal(err)
			}
			tc.change(&got)
			gotJSON, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			if err := checkServiceConfig(gotJSON, want); (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
	t.Run("empty", func(t *testing.T) {
		if checkServiceConfig(nil, want) == nil || checkServiceConfig([]byte("{"), want) == nil {
			t.Fatal("expected an error")
		}
	})
}

func TestCheckCompose(t *testing.T) {
	o := testOptions(t)
	want, err := RenderCompose(o)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		change  func(*composeDoc)
		wantErr bool
	}{
		{"same", func(*composeDoc) {}, false},
		{"missing service", func(d *composeDoc) { delete(d.Services, "gostfix") }, true},
		{"environment", func(d *composeDoc) {
			editService(d, "gostfix", func(s *serviceDoc) { s.Environment["TLS_CERT"] = "wrong" })
		}, true},
		{"extra host", func(d *composeDoc) {
			editService(d, "gostfix", func(s *serviceDoc) { s.ExtraHosts = s.ExtraHosts[1:] })
		}, true},
		{"service secret", func(d *composeDoc) { editService(d, "gostfix", func(s *serviceDoc) { s.Secrets = s.Secrets[1:] }) }, true},
		{"volume source", func(d *composeDoc) { editService(d, "gostfix", func(s *serviceDoc) { s.Volumes[0].Source += "x" }) }, true},
		{"volume target", func(d *composeDoc) { editService(d, "gostfix", func(s *serviceDoc) { s.Volumes[0].Target += "x" }) }, true},
		{"volume readonly", func(d *composeDoc) {
			editService(d, "gostfix", func(s *serviceDoc) { s.Volumes[0].ReadOnly = !s.Volumes[0].ReadOnly })
		}, true},
		{"entrypoint", func(d *composeDoc) {
			editService(d, "gostfix", func(s *serviceDoc) { s.Entrypoint = []string{"wrong"} })
		}, true},
		{"hostname", func(d *composeDoc) { editService(d, "gostfix", func(s *serviceDoc) { s.Hostname = "wrong" }) }, true},
		{"secret file", func(d *composeDoc) { d.Secrets["dbpassword"] = secretFileDoc{File: "./other"} }, true},
		{"secret missing", func(d *composeDoc) { delete(d.Secrets, "dbuser") }, true},
		{"mongo volume", func(d *composeDoc) { editService(d, "mongo", func(s *serviceDoc) { s.Volumes = nil }) }, true},
		{"depends on", func(d *composeDoc) {
			editService(d, "gostfix", func(s *serviceDoc) { delete(s.DependsOn, "mongo") })
		}, true},
		{"port", func(d *composeDoc) { editService(d, "gostfix", func(s *serviceDoc) { s.Ports = s.Ports[1:] }) }, true},
		{"gostfix image", func(d *composeDoc) { editService(d, "gostfix", func(s *serviceDoc) { s.Image = "wrong" }) }, true},
		{"other image", func(d *composeDoc) { editService(d, "mongo", func(s *serviceDoc) { s.Image = "wrong" }) }, false},
		{"host port", func(d *composeDoc) { editService(d, "gostfix", func(s *serviceDoc) { s.Ports[0] = "1:" + s.Ports[0] }) }, false},
		{"restart", func(d *composeDoc) { editService(d, "gostfix", func(s *serviceDoc) { s.Restart = "wrong" }) }, false},
		{"pull policy", func(d *composeDoc) { editService(d, "gostfix", func(s *serviceDoc) { s.PullPolicy = "wrong" }) }, false},
		{"additional service", func(d *composeDoc) { d.Services["extra"] = serviceDoc{Image: "extra"} }, false},
		{"additional volume", func(d *composeDoc) {
			editService(d, "gostfix", func(s *serviceDoc) { s.Volumes = append(s.Volumes, volumeDoc{Source: "extra", Target: "/extra"}) })
		}, false},
		{"additional environment", func(d *composeDoc) { editService(d, "gostfix", func(s *serviceDoc) { s.Environment["EXTRA"] = "yes" }) }, false},
		{"additional host", func(d *composeDoc) {
			editService(d, "gostfix", func(s *serviceDoc) { s.ExtraHosts = append(s.ExtraHosts, "extra:host-gateway") })
		}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var doc composeDoc
			if err := yaml.Unmarshal(want, &doc); err != nil {
				t.Fatal(err)
			}
			tc.change(&doc)
			got, err := yaml.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			if err := checkCompose(got, want); (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}

	t.Run("external mongo", func(t *testing.T) {
		o := testOptions(t)
		o.Mongo = MongoOptions{Mode: MongoExternal, Host: "localhost", Port: 27017}
		want, err := RenderCompose(o)
		if err != nil {
			t.Fatal(err)
		}
		var doc composeDoc
		if err := yaml.Unmarshal(want, &doc); err != nil {
			t.Fatal(err)
		}
		editService(&doc, "gostfix", func(s *serviceDoc) {
			for i, host := range s.ExtraHosts {
				if host == "host.docker.internal:host-gateway" {
					s.ExtraHosts = append(s.ExtraHosts[:i], s.ExtraHosts[i+1:]...)
				}
			}
		})
		got, err := yaml.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkCompose(got, want); err == nil {
			t.Fatal("expected missing ExtraHosts entry to fail")
		}
	})

	t.Run("certbot", func(t *testing.T) {
		o := testOptions(t)
		o.Cert = CertOptions{Mode: CertLetsEncrypt, Email: "a@example.org", AgreeTOS: true}
		want, err := RenderCompose(o)
		if err != nil {
			t.Fatal(err)
		}
		certTests := []struct {
			name    string
			change  func(*composeDoc)
			wantErr bool
		}{
			{"missing service", func(d *composeDoc) { delete(d.Services, "certbot") }, true},
			{"entrypoint", func(d *composeDoc) { editService(d, "certbot", func(s *serviceDoc) { s.Entrypoint = nil }) }, true},
			{"port", func(d *composeDoc) { editService(d, "certbot", func(s *serviceDoc) { s.Ports = nil }) }, true},
			{"volume", func(d *composeDoc) { editService(d, "certbot", func(s *serviceDoc) { s.Volumes = nil }) }, true},
			{"image", func(d *composeDoc) { editService(d, "certbot", func(s *serviceDoc) { s.Image = "other" }) }, false},
		}
		for _, tc := range certTests {
			t.Run(tc.name, func(t *testing.T) {
				var doc composeDoc
				if err := yaml.Unmarshal(want, &doc); err != nil {
					t.Fatal(err)
				}
				tc.change(&doc)
				got, err := yaml.Marshal(doc)
				if err != nil {
					t.Fatal(err)
				}
				if err := checkCompose(got, want); (err != nil) != tc.wantErr {
					t.Fatalf("error = %v, wantErr %v", err, tc.wantErr)
				}
			})
		}
	})

	t.Run("label", func(t *testing.T) {
		text := strings.Replace(string(want), "    gostfix:\n", "    gostfix:\n        labels: {a: b}\n", 1)
		if !strings.Contains(text, "        labels: {a: b}") {
			t.Fatal("label was not inserted")
		}
		if err := checkCompose([]byte(text), want); err != nil {
			t.Fatal(err)
		}
	})
}

// TestCheckComposeEverythingRendered damages every single rendered value.
func TestCheckComposeEverythingRendered(t *testing.T) {
	external := testOptions(t)
	external.Mongo = MongoOptions{Mode: MongoExternal, Host: "localhost", Port: 27017}
	external.Cert = CertOptions{Mode: CertLetsEncrypt, Email: "a@example.org", AgreeTOS: true}
	for _, o := range []Options{testOptions(t), external} {
		want, err := RenderCompose(o)
		if err != nil {
			t.Fatal(err)
		}
		reject := func(what string, change func(*composeDoc)) {
			t.Helper()
			var doc composeDoc
			if err := yaml.Unmarshal(want, &doc); err != nil {
				t.Fatal(err)
			}
			change(&doc)
			got, err := yaml.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			if checkCompose(got, want) == nil {
				t.Errorf("%s was accepted", what)
			}
		}
		var rendered composeDoc
		if err := yaml.Unmarshal(want, &rendered); err != nil {
			t.Fatal(err)
		}
		for name := range rendered.Secrets {
			reject("no secret "+name, func(d *composeDoc) { delete(d.Secrets, name) })
			reject("other secret "+name, func(d *composeDoc) { d.Secrets[name] = secretFileDoc{File: "./x"} })
		}
		for name, service := range rendered.Services {
			reject("no service "+name, func(d *composeDoc) { delete(d.Services, name) })
			edit := func(what string, change func(*serviceDoc)) {
				t.Helper()
				reject(name+": "+what, func(d *composeDoc) { editService(d, name, change) })
			}
			for key := range service.Environment {
				edit("no "+key, func(s *serviceDoc) { delete(s.Environment, key) })
				edit("other "+key, func(s *serviceDoc) { s.Environment[key] = "x" })
			}
			for key := range service.DependsOn {
				edit("no dependency "+key, func(s *serviceDoc) { delete(s.DependsOn, key) })
			}
			for i := range service.ExtraHosts {
				edit("no host "+service.ExtraHosts[i], func(s *serviceDoc) { s.ExtraHosts = slices.Delete(s.ExtraHosts, i, i+1) })
			}
			for i := range service.Secrets {
				edit("no secret "+service.Secrets[i], func(s *serviceDoc) { s.Secrets = slices.Delete(s.Secrets, i, i+1) })
			}
			for i := range service.Ports {
				edit("no port "+service.Ports[i], func(s *serviceDoc) { s.Ports = slices.Delete(s.Ports, i, i+1) })
				edit("other port "+service.Ports[i], func(s *serviceDoc) { s.Ports[i] += "1" })
			}
			for i := range service.Volumes {
				edit("no volume "+service.Volumes[i].Target, func(s *serviceDoc) { s.Volumes = slices.Delete(s.Volumes, i, i+1) })
				edit("other type", func(s *serviceDoc) { s.Volumes[i].Type = "bogus" })
				edit("no type", func(s *serviceDoc) { s.Volumes[i].Type = "" })
				edit("other source", func(s *serviceDoc) { s.Volumes[i].Source += "x" })
				edit("other target", func(s *serviceDoc) { s.Volumes[i].Target += "x" })
				edit("other access", func(s *serviceDoc) { s.Volumes[i].ReadOnly = !s.Volumes[i].ReadOnly })
			}
			edit("other entrypoint", func(s *serviceDoc) { s.Entrypoint = append(s.Entrypoint, "x") })
			if service.Hostname != "" {
				edit("other host name", func(s *serviceDoc) { s.Hostname = "x" })
			}
		}
	}
}
