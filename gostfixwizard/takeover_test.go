package main

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gostfix/wizard"
)

// handWritten is a server that was set up without the wizard: nginx, certbot and
// MongoDB belong to the machine, and a firewall rule needs the subnet.
const handWritten = `name: mail-server
services:
  gostfix:
    image: gostfix:by-hand
    pull_policy: never
    environment:
      TLS_CERT: /etc/letsencrypt/live/mail.example.com/fullchain.pem
      TLS_KEY: /etc/letsencrypt/live/mail.example.com/privkey.pem
    ports: ["192.0.2.1:25:25", "127.0.0.1:65200:65200"]
    secrets: [dbuser, dbpassword]
    volumes:
      - ./config:/config:ro
      - ./mail:/postfix
      - ./queue:/var/spool/postfix
    logging: {driver: local}
secrets:
  dbuser: {file: ./secrets/dbuser}
  dbpassword: {file: ./secrets/dbpassword}
networks:
  default: {ipam: {config: [{subnet: 172.28.65.0/24}]}}
`

const byHand = "gostfix:by-hand"

// existingByHand runs with the image byHand, which is buildA.
func existingByHand(t *testing.T) (string, *fakeDocker) {
	t.Helper()
	dir := existingExternal(t)
	certbotDir(t)
	issue(t)
	for _, name := range []string{"gostfixwizard.json", "certs", "secrets", "db"} {
		if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "secrets"), 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "secrets", "dbuser"), "gostfix")
	writeFile(t, filepath.Join(dir, "secrets", "dbpassword"), "secret")
	writeFile(t, filepath.Join(dir, "compose.yaml"), handWritten)
	id := imageID(installedBuild)
	docker := &fakeDocker{dir: dir, project: "mail-server", runs: id,
		tags: map[string]string{byHand: id}, images: map[string]wizard.Build{id: installedBuild}}
	source(t, buildB)
	return dir, docker
}

// takeOver keeps every setting that was found, the user exists.
func takeOver(t *testing.T, docker *fakeDocker, dir string, more ...string) (string, error) {
	t.Helper()
	number := choice(t, docker, dir, "Take it over")
	docker.commands = nil
	return runWizard(t, docker, nil, append(takeOverAnswers(dir, number), more...)...)
}

// Domain, host, access, address, port, mail address, 587, database, its address, port and
// credentials, mailboxes, delivery, encryption, users exist, user, name, certificate, staging, confirmation.
func takeOverAnswers(dir, number string) []string {
	return []string{dir, number, "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "alice@example.com", "", "", "", "y"}
}

func missing(t *testing.T, elem ...string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(elem...)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s exists", filepath.Join(elem...))
	}
}

// isByHand checks that the server is what it was before the wizard.
func isByHand(t *testing.T, docker *fakeDocker, dir string, config map[string]string) {
	t.Helper()
	sameConfiguration(t, config, configuration(t, dir))
	missing(t, dir, "gostfixwizard.json")
	missing(t, dir, "compose.override.yaml")
	if docker.runs != imageID(installedBuild) || docker.stopped || docker.removed || docker.project != "mail-server" || hookExists() {
		t.Errorf("runs %s, stopped %v, removed %v, project %q, hook %v", docker.runs, docker.stopped, docker.removed, docker.project, hookExists())
	}
}

func isTakenOver(t *testing.T, docker *fakeDocker, dir string, b wizard.Build) {
	t.Helper()
	if docker.runs != imageID(b) || docker.stopped || docker.project != "gostfix" || !hookExists() {
		t.Errorf("runs %s, stopped %v, project %q, hook %v", docker.runs, docker.stopped, docker.project, hookExists())
	}
	if s := stateOf(t, dir); s.Attempt != nil || s.Installed == nil || *s.Installed != b || s.WebPort != 65200 {
		t.Errorf("state = %+v", s)
	}
	contains(t, read(t, dir, "compose.override.yaml"), "172.28.65.0/24", "driver: local")
	contains(t, read(t, dir, "compose.yaml"), "192.0.2.1:25:25", "127.0.0.1:65200:65200", "image: gostfix:local")
	if read(t, dir, "secrets", "external-dbpassword") != "secret" || strings.Contains(read(t, dir, "compose.yaml"), "587") {
		t.Error("the settings aren't those of before")
	}
	if read(t, dir, "certs", "fullchain.pem") != read(t, wizard.LetsEncryptDir, "live", certbotHost, "fullchain.pem") {
		t.Error("the certificate isn't the one of certbot")
	}
}

func TestTakeOverUpdateAndGoBack(t *testing.T) {
	dir, docker := existingByHand(t)
	writeFile(t, filepath.Join(dir, "config", "main.cf"), "# mine\n"+read(t, dir, "config", "main.cf"))
	out, err := takeOver(t, docker, dir)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	inOrder(t, docker, "compose.override.yaml --project-directory "+dir+" config", "docker build", "docker stop", "cp -a /source",
		"docker tag "+imageID(installedBuild)+" gostfix:attempt", "-p mail-server down", "--force-recreate")
	isTakenOver(t, docker, dir, buildB)
	if docker.has(certonly) || docker.has("user add") || docker.has("migrate") {
		t.Errorf("%q", docker.commands)
	}
	contains(t, read(t, dir, "config", "main.cf"), "# mine")
	contains(t, out, "networks, logging of gostfix", "Changed by hand, they stay as they are: config/main.cf", "proxy_pass https://127.0.0.1:65200;")

	// Now it is an installation like every other one.
	for _, b := range []wizard.Build{buildC, buildB} {
		source(t, b)
		if b == buildC {
			docker.distance = ""
			if out, err := runWizard(t, docker, nil, dir, choice(t, docker, dir, "Update gostfix to"), "y"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if matches, _ := filepath.Glob(filepath.Join(dir, "config", "*.new")); len(matches) > 0 {
				t.Errorf("files to compare: %q", matches)
			}
		} else if out, err := goBack(t, docker, dir, "y"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		isTakenOver(t, docker, dir, b)
	}
}

func TestTakeOverGoesBackByHand(t *testing.T) {
	dir, docker := existingByHand(t)
	config := configuration(t, dir)
	for range 2 {
		if out, err := takeOver(t, docker, dir); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		writeFile(t, filepath.Join(dir, "mail", "new"), "mail")
		docker.commands = nil
		if out, err := goBack(t, docker, dir, "y"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		inOrder(t, docker, "docker stop", "cp -a /source", "-p gostfix down", "--force-recreate")
		isByHand(t, docker, dir, config)
		if read(t, dir, "mail", "new") != "mail" {
			t.Error("the new mail is lost")
		}
	}
}

func TestTakeOverFailsAndGoesBack(t *testing.T) {
	for _, part := range []string{"docker tag", "-p mail-server down", "--force-recreate"} {
		dir, docker := existingByHand(t)
		config := configuration(t, dir)
		failed := false
		docker.broken = func(command string) bool {
			fails := !failed && strings.Contains(command, part)
			failed = failed || fails
			return fails
		}
		out, err := takeOver(t, docker, dir, "y")
		if err == nil || !failed || !strings.Contains(err.Error(), "The wizard went back") {
			t.Fatalf("%s: %v\n%s", part, err, out)
		}
		isByHand(t, docker, dir, config)
	}
}

func TestTakeOverRefused(t *testing.T) {
	refused := func(name string, prepare func(string, *fakeDocker), flags ...string) {
		t.Run(name, func(t *testing.T) {
			dir, docker := existingByHand(t)
			number := choice(t, docker, dir, "Take it over")
			prepare(dir, docker)
			before := snapshot(t, filepath.Dir(dir))
			out, err := runWizard(t, docker, flags, takeOverAnswers(dir, number)...)
			// The form refuses Let's Encrypt itself, and there are no more answers.
			if !errors.Is(err, wizard.ErrAborted) && (err == nil || !strings.Contains(strings.ToLower(err.Error()), "nothing was changed")) {
				t.Errorf("%v\n%s", err, out)
			}
			for _, backup := range backups(t, dir) { // an incomplete copy is left for the user
				if name != "backup" {
					t.Errorf("%s exists", backup)
				}
				_ = os.RemoveAll(backup)
			}
			onlyRead(t, &fakeDocker{}, filepath.Dir(dir), before)
			if docker.stopped || docker.removed || hookExists() {
				t.Errorf("%q", docker.commands)
			}
		})
	}
	refused("without start", func(string, *fakeDocker) {}, "-no-start")
	refused("compose doesn't understand the files", func(_ string, f *fakeDocker) { f.fail = "compose.override.yaml" })
	refused("build", func(_ string, f *fakeDocker) { f.fail = "docker build" })
	refused("certbot", func(_ string, f *fakeDocker) { f.fail = "certbot --version" })
	refused("backup", func(_ string, f *fakeDocker) { f.fail = "cp -a /source" })
}

// An override that stays is part of the check.
func TestTakeOverChecksOverride(t *testing.T) {
	dir, docker := existingByHand(t)
	plain := strings.Split(strings.Replace(handWritten, "    logging: {driver: local}\n", "", 1), "networks:")[0]
	writeFile(t, filepath.Join(dir, "compose.yaml"), plain)
	writeFile(t, filepath.Join(dir, "compose.override.yaml"), "services: {gostfix: {image: \"gostfix:other\"}}\n")
	out, err := takeOver(t, docker, dir)
	if err == nil || !strings.Contains(err.Error(), "gostfix:other") || docker.has("docker build") {
		t.Errorf("%v\n%s", err, out)
	}
}

// afterCopy calls do once the data was copied.
type afterCopy struct {
	*fakeDocker
	do func()
}

func (a afterCopy) Run(ctx context.Context, stdin io.Reader, out io.Writer, name string, args ...string) error {
	err := a.fakeDocker.Run(ctx, stdin, out, name, args...)
	if strings.Contains(strings.Join(args, " "), "cp -a /source") {
		a.do()
	}
	return err
}

// If the directories can't be exchanged the server of before the attempt to go back runs on.
func TestTakeOverGoBackCantSwap(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may write everywhere")
	}
	dir, docker := existingByHand(t)
	if out, err := takeOver(t, docker, dir); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	setFlags(t, dir, true, false)
	back := choice(t, docker, dir, "Go back to")
	docker.commands = nil
	parent := filepath.Dir(dir)
	defer os.Chmod(parent, 0755)
	out, err := runWizard(t, afterCopy{docker, func() { _ = os.Chmod(parent, 0555) }}, nil, dir, back, "y")
	if err == nil || !strings.Contains(err.Error(), "nothing was changed") || docker.stopped || docker.removed {
		t.Errorf("stopped %v, removed %v: %v\n%s", docker.stopped, docker.removed, err, out)
	}
}

func TestTakeOverConflict(t *testing.T) {
	dir, docker := existingByHand(t)
	writeFile(t, filepath.Join(dir, "compose.override.yaml"), "services: {}\n")
	out, err := runWizard(t, docker, nil, dir, "1")
	if err != nil || strings.Contains(out, "Take it over") {
		t.Errorf("%v\n%s", err, out)
	}
	contains(t, out, "can't be taken over", "compose.override.yaml")
}

// Whatever was interrupted, the wizard can finish it and it can go back.
func TestTakeOverInterrupted(t *testing.T) {
	steps := 0
	for number := 0; ; number++ {
		again := true
		for _, finish := range []bool{true, false} {
			dir, docker := existingByHand(t)
			config := configuration(t, dir)
			answers := takeOverAnswers(dir, choice(t, docker, dir, "Take it over"))
			docker.commands = nil
			n := 0
			if !crashesAt(t, docker, func(command string) bool {
				if command == "certbot --version" { // also asked by the form, in another goroutine
					return false
				}
				n++
				return n > number
			}, answers...) {
				again = false
				break
			}
			if _, err := os.Stat(filepath.Join(dir, "gostfixwizard.json")); err != nil {
				if !docker.removed {
					sameConfiguration(t, config, configuration(t, dir))
				} else {
					t.Fatalf("%d: the way back isn't known", number)
				}
				break // nothing but the backup was made
			}
			steps++
			if finish {
				label := "(Take it over|Update gostfix to|Restore what is missing)"
				if strings.Contains(read(t, dir, "compose.yaml"), byHand) {
					if out, err := takeOver(t, docker, dir); err != nil {
						t.Fatalf("%d: %v\n%s", number, err, out)
					}
				} else if out, err := runWizard(t, docker, nil, dir, choice(t, docker, dir, label), "y"); err != nil {
					t.Fatalf("%d: %v\n%s", number, err, out)
				}
				isTakenOver(t, docker, dir, buildB)
			} else {
				if out, err := goBack(t, docker, dir, "y"); err != nil {
					t.Fatalf("%d: %v\n%s", number, err, out)
				}
				isByHand(t, docker, dir, config)
			}
		}
		if !again {
			break
		}
	}
	if steps < 10 {
		t.Errorf("only %d interruptions", steps)
	}
}

// A newer data format was tried: files and database go back together, and an
// image without the format check can't check it itself.
func TestTakeOverMigratesAndGoesBack(t *testing.T) {
	dir, docker := existingByHand(t)
	id := "sha256:old"
	docker.runs, docker.tags[byHand] = id, id
	docker.images = map[string]wizard.Build{id: {}}
	docker.silent = map[string]bool{id: true}
	source(t, format2)
	config := configuration(t, dir)
	answers := takeOverAnswers(dir, choice(t, docker, dir, "Take it over"))
	// The external database is backed up, write the configuration.
	if out, err := runWizard(t, docker, nil, append(answers, "y")...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	inOrder(t, docker, "-p mail-server down", "manage migrate", "--force-recreate")
	writeFile(t, filepath.Join(dir, "mail", "new"), "mail")
	docker.commands = nil
	if out, err := goBack(t, docker, dir, "y", "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	i := docker.index("check-format")
	if i < 0 || strings.Count(docker.commands[i], " -f ") != 2 {
		t.Errorf("the check would run in the old image: %q", docker.commands)
	}
	inOrder(t, docker, "-p gostfix down", "check-format -expect 1", "--force-recreate")
	sameConfiguration(t, config, configuration(t, dir))
	missing(t, dir, "gostfixwizard.json")
	missing(t, dir, "compose.override.yaml")
	missing(t, dir, "mail", "new")
	if docker.runs != id || docker.project != "mail-server" || hookExists() {
		t.Errorf("runs %s, project %q", docker.runs, docker.project)
	}
}

func TestTakeOverGoBackInterrupted(t *testing.T) {
	steps := 0
	for number := 0; ; number++ {
		dir, docker := existingByHand(t)
		config := configuration(t, dir)
		if out, err := takeOver(t, docker, dir); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		back := choice(t, docker, dir, "Go back to")
		if !crashes(t, docker, number, dir, back, "y") {
			break
		}
		steps++
		if _, err := os.Stat(filepath.Join(dir, "gostfixwizard.json")); err == nil {
			if out, err := goBack(t, docker, dir, "y"); err != nil {
				t.Fatalf("%d: %v\n%s", number, err, out)
			}
		}
		isByHand(t, docker, dir, config)
	}
	if steps < 10 {
		t.Errorf("only %d interruptions", steps)
	}
}

// compose.yaml of before names an image that the user may have removed or built
// again since. And an installation of the wizard stays one if its state is lost.
func TestRecoveryKnowsWhereItCameFrom(t *testing.T) {
	dir, docker := existingByHand(t)
	if out, err := takeOver(t, docker, dir); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r := stateOf(t, dir).Previous; r == nil || r.Origin != wizard.OriginHand || r.Image != byHand {
		t.Fatalf("Previous = %+v", r)
	}
	docker.tags[byHand] = imageID(buildB)
	if out, err := goBack(t, docker, dir, "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if docker.tags[byHand] != imageID(installedBuild) || docker.runs != imageID(installedBuild) {
		t.Errorf("runs %s, tags %v", docker.runs, docker.tags)
	}

	dir, docker = updated(t)
	r := stateOf(t, dir).Previous
	if err := os.Remove(filepath.Join(r.Backup, "gostfixwizard.json")); err != nil {
		t.Fatal(err)
	}
	if r.HandWritten() {
		t.Error("the wizard made it")
	}
	if out, err := goBack(t, docker, dir, "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "gostfixwizard.json")); err != nil {
		t.Errorf("the state is forgotten: %v", err)
	}
}
