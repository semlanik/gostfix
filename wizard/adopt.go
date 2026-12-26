package wizard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

// overrideFile is merged by compose, the wizard writes it only when it takes over
// an installation.
const overrideFile = "compose.override.yaml"

// Adoption describes a compose.yaml that wasn't written by the wizard.
type Adoption struct {
	Project  string   // of compose, "" if the file has none
	Image    string   // of gostfix
	Override []byte   // what goes to compose.override.yaml, nil: nothing
	Moved    []string // the same in words
	Conflict string   // why it can't be taken over
}

// Keys of the services that the wizard writes itself. The other ones that need
// a closer look are in leftoverKeys.
var (
	gostfixKeys = []string{"image", "build", "pull_policy", "restart", "hostname", "entrypoint", "command", "healthcheck"}
	mongoKeys   = []string{"image", "build", "pull_policy", "restart", "entrypoint", "healthcheck", "environment", "secrets", "volumes"}
)

// dataMounts are the directories of the container that have to be in the data
// directory, otherwise mail or database would be left behind.
var dataMounts = map[string]string{"/config": "config", "/postfix": "mail", "/var/spool/postfix": "queue", "/data/db": "db"}

// FindAdoption returns nil if there is nothing to take over: no installation, or
// one of the wizard.
func FindAdoption(dir string) (*Adoption, error) {
	data, err := os.ReadFile(filepath.Join(dir, composeFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	doc, err := readCompose(data)
	if err != nil { // the inspection reports it
		return nil, nil
	}
	gostfix, ok := doc.Services[serviceGostfix]
	if !ok || gostfix.Image == imageTag && (doc.Name == "" || doc.Name == projectName) {
		return nil, nil
	}
	if exists(filepath.Join(dir, stateFile)) {
		o, err := LoadState(dir)
		if err != nil || o.Attempt == nil || !o.Attempt.HandWritten() {
			return nil, nil
		}
	}

	a := &Adoption{Project: doc.Name, Image: gostfix.Image}
	if a.Override, a.Moved, err = leftovers(data, RecoverOptions(dir).Domain); err != nil {
		return nil, fmt.Errorf("%s: %w", composeFile, err)
	}
	for _, service := range []string{serviceGostfix, serviceMongo} {
		for _, volume := range doc.Services[service].Volumes {
			name, ok := dataMounts[volume.Target]
			if ok && !sameDir(dir, volume, name) {
				a.Conflict = fmt.Sprintf("%s has %s in %s, but the wizard keeps it in %s. Stop the server and move it there first",
					composeFile, volume.Target, volume.Source, filepath.Join(dir, name))
				return a, nil
			}
		}
	}
	if _, ok := doc.Services[serviceMongo]; ok {
		o := DefaultOptions()
		user, password := o.secretFiles()
		data, _ := os.ReadFile(filepath.Join(dir, user))
		if strings.TrimSpace(string(data)) != "root" || !usableSecret(filepath.Join(dir, password)) {
			a.Conflict = fmt.Sprintf("the MongoDB container has to have the user root, with this name in %s and the password in %s", filepath.Join(dir, user), filepath.Join(dir, password))
			return a, nil
		}
	}
	if found, err := os.ReadFile(filepath.Join(dir, overrideFile)); a.Override != nil && !errors.Is(err, fs.ErrNotExist) && !bytes.Equal(found, a.Override) {
		a.Conflict = fmt.Sprintf("these settings of %[1]s have to move to %[2]s, but that file exists already: %[3]s. Move them by hand first",
			composeFile, overrideFile, strings.Join(a.Moved, ", "))
	}
	return a, nil
}

func sameDir(dir string, volume volumeDoc, name string) bool {
	source := volume.Source
	if volume.Type != "bind" {
		return false
	}
	if !filepath.IsAbs(source) {
		source = filepath.Join(dir, source)
	}
	return filepath.Clean(source) == filepath.Join(dir, name)
}

// OverrideFile returns the file with the settings that the wizard doesn't have, or nothing.
func (a *Adoption) OverrideFile() []File {
	if a.Override == nil {
		return nil
	}
	return []File{{Path: overrideFile, Data: a.Override, Mode: 0644}}
}

// RemoveProject removes the containers and networks of the compose projects that
// use the data directory. Another project can't have the same subnet or ports.
func RemoveProject(ctx context.Context, r Runner, out io.Writer, compose []string, dir string, projects ...string) error {
	containers, err := ListContainers(ctx, r, dir)
	if err != nil {
		return err
	}
	for _, c := range containers {
		if c.Dir == dir {
			projects = append(projects, c.Project)
		}
	}
	slices.Sort(projects)
	for _, project := range slices.Compact(projects) {
		if project == "" {
			continue
		}
		if err := runStep(ctx, r, out, "Remove the containers of "+project, "", composeCommand(compose, Options{DataDir: dir}, []string{"-p", project, "down", "--remove-orphans"})); err != nil {
			return err
		}
	}
	return nil
}

// HandWritten tells that the installation wasn't one of the wizard.
func (r Recovery) HandWritten() bool {
	if r.Origin != "" {
		return r.Origin == OriginHand
	}
	return exists(r.Backup) && !exists(filepath.Join(r.Backup, stateFile))
}

// leftovers returns what RenderCompose doesn't write.
func leftovers(data []byte, domain string) (override []byte, moved []string, err error) {
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, nil, err
	}
	delete(doc, "name")
	delete(doc, "version")

	services := mapping(doc["services"])
	delete(services, serviceCertbot)
	rest := map[string][]string{}
	for service, clean := range map[string]func(map[string]any){
		serviceGostfix: func(s map[string]any) { cleanGostfix(s, domain) },
		serviceMongo:   func(s map[string]any) { removeKeys(s, mongoKeys) },
	} {
		s := mapping(services[service])
		clean(s)
		rest[service] = slices.Sorted(maps.Keys(s))
		if len(s) == 0 {
			delete(services, service)
		}
	}
	secrets := mapping(doc["secrets"])
	removeKeys(secrets, []string{"dbuser", "dbpassword"})
	for key, value := range map[string]map[string]any{"services": services, "secrets": secrets} {
		if len(value) == 0 {
			delete(doc, key)
		}
	}
	if len(doc) == 0 {
		return nil, nil, nil
	}

	for _, key := range slices.Sorted(maps.Keys(doc)) {
		if key != "services" {
			moved = append(moved, key)
		}
	}
	for _, service := range slices.Sorted(maps.Keys(services)) {
		if keys, ours := rest[service]; ours {
			moved = append(moved, strings.Join(keys, " and ")+" of "+service)
		} else {
			moved = append(moved, "the service "+service)
		}
	}
	text, err := yaml.Marshal(doc)
	comment := "# Moved here from the compose.yaml that gostfixwizard replaced. The wizard doesn't change this file.\n"
	return append([]byte(comment), text...), moved, err
}

// mapping returns an empty map for anything else.
func mapping(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func removeKeys(m map[string]any, keys []string) {
	for _, key := range keys {
		delete(m, key)
	}
}

func cleanGostfix(s map[string]any, domain string) {
	removeKeys(s, gostfixKeys)
	filter(s, "environment", func(v any) bool {
		name, _, _ := strings.Cut(text(v), "=")
		return name == "TLS_CERT" || name == "TLS_KEY"
	})
	filter(s, "extra_hosts", func(v any) bool {
		host := strings.FieldsFunc(text(v), func(r rune) bool { return r == ':' || r == '=' })
		return len(host) > 0 && (host[0] == domain || host[0] == dockerHost)
	})
	filter(s, "depends_on", func(v any) bool {
		name, _, _ := strings.Cut(text(v), "=")
		return name == serviceMongo || name == serviceCertbot
	})
	filter(s, "secrets", func(v any) bool {
		if long, ok := v.(map[string]any); ok {
			v = long["source"]
		}
		return text(v) == "dbuser" || text(v) == "dbpassword"
	})
	filter(s, "volumes", func(v any) bool {
		target := volumeOf(v).Target
		return dataMounts[target] != "" || target == "/certs" || target == "/etc/letsencrypt" || strings.HasPrefix(target, "/certs/") || strings.HasPrefix(target, "/etc/letsencrypt/")
	})
	seen := map[string]bool{}
	filter(s, "ports", func(v any) bool {
		// The wizard publishes each port once, RecoverOptions takes the first.
		port := portContainer(portText(v))
		first := !seen[port]
		seen[port] = true
		return first && (port == "25" || port == "587" || port == "65200")
	})
}

// filter removes entries of a list or a mapping, ours gets "KEY=VALUE" of the latter.
func filter(s map[string]any, key string, ours func(any) bool) {
	switch v := s[key].(type) {
	case []any:
		if v = slices.DeleteFunc(slices.Clone(v), ours); len(v) > 0 {
			s[key] = v
			return
		}
	case map[string]any:
		maps.DeleteFunc(v, func(name string, value any) bool { return ours(name + "=" + text(value)) })
		if len(v) > 0 {
			return
		}
	}
	delete(s, key)
}
