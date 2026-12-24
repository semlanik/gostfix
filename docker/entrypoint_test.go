package docker

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// entrypoint runs a copy of the script whose absolute paths are in a temporary
// directory. Everything that needs root or the image is a stub that writes its
// name and arguments to a log.
type entrypoint struct {
	t    *testing.T
	root string
}

const stub = `#!/bin/sh
echo "${0##*/} $*" >> "$LOG"
`

func newEntrypoint(t *testing.T) *entrypoint {
	t.Helper()
	e := &entrypoint{t: t, root: t.TempDir()}
	script, err := os.ReadFile("entrypoint.sh")
	if err != nil {
		t.Fatal(err)
	}
	paths := regexp.MustCompile(`/(config|gostfix/|postfix\b|etc/|run/|var/|tmp/)`)
	moved := paths.ReplaceAllStringFunc(string(script), func(path string) string { return e.root + path })
	// Paths of paths were moved twice: /etc/postfix, /run/gostfix/, "$x/postfix".
	double := regexp.MustCompile(`(` + regexp.QuoteMeta(e.root) + `/[a-z/]*)` + regexp.QuoteMeta(e.root))
	for double.MatchString(moved) {
		moved = double.ReplaceAllString(moved, "$1")
	}
	e.write("entrypoint.sh", moved, 0755)

	for _, name := range []string{"config/main.cf", "config/master.cf", "config/main.ini", "config/gostfix.json", "certs/cert", "certs/key"} {
		e.write(name, name, 0644)
	}
	for _, dir := range []string{"etc/postfix", "gostfix/data", "postfix", "run", "var/spool/postfix", "tmp"} {
		if err := os.MkdirAll(filepath.Join(e.root, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	e.write("postfix/alice@example.com", "From old mail\n", 0644)

	for _, name := range []string{"chown", "chmod"} {
		e.write("bin/"+name, stub, 0755)
	}
	e.write("bin/su-exec", stub+"shift\nexec \"$@\"\n", 0755)
	e.write("bin/postmap", stub+`touch "${1#lmdb:}.lmdb"`+"\n", 0755)
	// Without the options that need root.
	e.write("bin/install", stub+`while [ $# -gt 0 ]; do
    case "$1" in
    -o | -g | -m) shift 2 ;;
    -d) shift; dir=1 ;;
    *) break ;;
    esac
done
if [ "${dir:-}" ]; then
    # -o, -g and -m may follow -d
    while [ $# -gt 1 ]; do shift; done
    exec mkdir -p "$1"
fi
exec cp "$@"
`, 0755)
	e.write("bin/postfix", stub+`[ "$1" != start-fg ] || exec sleep 0.2
`, 0755)
	e.write("gostfix/bin/gostfix", stub+"exec sleep 0.2\n", 0755)
	e.write("gostfix/bin/gostfixmanage", stub+`case "$1" in check-format) exit "${CHECK:-0}" ;; esac
`, 0755)
	return e
}

func (e *entrypoint) write(name, content string, mode os.FileMode) {
	e.t.Helper()
	path := filepath.Join(e.root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		e.t.Fatal(err)
	}
}

// run returns the log. The script itself never ends without an error.
func (e *entrypoint) run(check string, args ...string) (log []string, code int) {
	e.t.Helper()
	command := exec.Command(filepath.Join(e.root, "entrypoint.sh"), args...)
	command.Env = []string{
		"PATH=" + filepath.Join(e.root, "bin") + ":" + os.Getenv("PATH"),
		"LOG=" + filepath.Join(e.root, "log"), "CHECK=" + check,
		"TLS_CERT=" + filepath.Join(e.root, "certs/cert"), "TLS_KEY=" + filepath.Join(e.root, "certs/key"),
	}
	command.WaitDelay = 5 * time.Second
	done := time.AfterFunc(30*time.Second, func() { _ = command.Process.Kill() })
	defer done.Stop()
	out, _ := command.CombinedOutput()
	e.t.Logf("%s", out)
	data, err := os.ReadFile(filepath.Join(e.root, "log"))
	if err != nil {
		e.t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(strings.ReplaceAll(string(data), e.root, "")), "\n"), command.ProcessState.ExitCode()
}

// mail describes everything in /postfix.
func (e *entrypoint) mail() string {
	e.t.Helper()
	var b strings.Builder
	dir := filepath.Join(e.root, "postfix")
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		b.WriteString(path + info.Mode().String() + info.ModTime().String())
		if entry.Type().IsRegular() {
			data, err := os.ReadFile(path)
			b.Write(data)
			return err
		}
		return nil
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return b.String()
}

func index(log []string, prefix string) int {
	return slices.IndexFunc(log, func(line string) bool { return strings.HasPrefix(line, prefix) })
}

// Commands that change /postfix or let something else do that.
var changes = []string{"postfix ", "gostfix ", "postmap ", "chown gostfix:gostfix /postfix", "chmod 0755 /postfix"}

func TestEntrypointStart(t *testing.T) {
	e := newEntrypoint(t)
	log, _ := e.run("0")
	check := index(log, "gostfixmanage check-format -init")
	if check < 0 {
		t.Fatalf("no check: %q", log)
	}
	for _, change := range changes {
		if i := index(log, change); i < check {
			t.Errorf("%q runs before the check or never: %q", change, log)
		}
	}
	if copied := index(log, "install -o root -g root -m 0644 /config/main.ini"); copied < 0 || copied > check {
		t.Errorf("the check needs the configuration: %q", log)
	}
	if index(log, "su-exec gostfix /gostfix/bin/gostfixmanage check-format") >= 0 {
		t.Error("a new directory doesn't belong to gostfix yet, the check has to run as root")
	}
	if postfix, owner := index(log, "postfix start-fg"), index(log, "chown gostfix:gostfix"); postfix < owner {
		t.Errorf("postfix starts before the directory is prepared: %q", log)
	}
	for _, name := range []string{"postfix/vmailbox.lmdb", "postfix/attachments", "etc/postfix/tls/key.pem"} {
		if _, err := os.Stat(filepath.Join(e.root, name)); err != nil {
			t.Error(err)
		}
	}
}

func TestEntrypointRefusesFormat(t *testing.T) {
	for _, args := range [][]string{nil, {"manage", "user", "add", "bob@example.com"}} {
		e := newEntrypoint(t)
		before := e.mail()
		// The second time is the automatic restart of the container.
		for range 2 {
			log, code := e.run("1", args...)
			if code == 0 {
				t.Errorf("%q: the script succeeded", args)
			}
			for _, change := range changes {
				if index(log, change) >= 0 {
					t.Errorf("%q: %q ran with data of another format: %q", args, change, log)
				}
			}
			if index(log, "gostfixmanage user") >= 0 {
				t.Errorf("the user was added: %q", log)
			}
		}
		if after := e.mail(); after != before {
			t.Errorf("%q: /postfix was changed:\n%s\n%s", args, before, after)
		}
	}
}

func TestEntrypointManage(t *testing.T) {
	e := newEntrypoint(t)
	log, code := e.run("0", "manage", "user", "add", "bob@example.com")
	check, add := index(log, "gostfixmanage check-format -init"), index(log, "gostfixmanage user add bob@example.com")
	if code != 0 || check < 0 || add < check || index(log, "su-exec gostfix /gostfix/bin/gostfixmanage user") < 0 {
		t.Errorf("exit %d: %q", code, log)
	}
	if index(log, "postfix ") >= 0 {
		t.Errorf("postfix was started: %q", log)
	}
}

// They are the way out of a refused format, so nothing may check it before.
func TestEntrypointFormatCommands(t *testing.T) {
	for _, args := range [][]string{{"manage", "migrate"}, {"manage", "check-format", "-expect", "1"}} {
		e := newEntrypoint(t)
		before := e.mail()
		log, code := e.run("3", args...)
		if want := map[string]int{"migrate": 0, "check-format": 3}[args[1]]; code != want {
			t.Errorf("%q: exit %d, want the one of the command, %d", args, code, want)
		}
		var ran []string
		for _, line := range log {
			if strings.HasPrefix(line, "gostfixmanage ") {
				ran = append(ran, line)
			}
		}
		if want := "gostfixmanage " + strings.Join(args[1:], " "); len(ran) != 1 || ran[0] != want {
			t.Errorf("ran %q, want only %q", ran, want)
		}
		for _, change := range changes {
			if index(log, change) >= 0 {
				t.Errorf("%q: %q ran: %q", args, change, log)
			}
		}
		if asUser := index(log, "su-exec gostfix ") >= 0; asUser != (args[1] == "migrate") {
			t.Errorf("%q: runs as gostfix: %v", args, asUser)
		}
		if e.mail() != before {
			t.Errorf("%q: /postfix was changed", args)
		}
	}
}

func TestEntrypointHealthcheck(t *testing.T) {
	const ports = "tcp 0 0 0.0.0.0:25 0.0.0.0:* LISTEN\ntcp 0 0 :::65200 :::* LISTEN\ntcp 0 0 127.0.0.1:65201 0.0.0.0:* LISTEN\n"
	port := func(p string) string { return "tcp 0 0 127.0.0.1:" + p + " 0.0.0.0:* LISTEN\n" }
	for _, tt := range []struct {
		name, postfix, listening string
		healthy                  bool
	}{
		{"file", "gostfix:\ninet:127.0.0.1:65201\n", ports, true},
		{"nothing set", "virtual\nsmtpd\n", ports, true},
		{"nothing listens", "gostfix:\nsmtpd\n", "", false},
		{"no web server", "gostfix:\nsmtpd\n", strings.Replace(ports, ":65200", ":1", 1), false},
		{"no SASL server", "gostfix:\nsmtpd\n", strings.Replace(ports, ":65201", ":1", 1), false},
		{"other SASL port", "gostfix:\ninet:127.0.0.1:7001\n", strings.Replace(ports, ":65201", ":7001", 1), true},
		{"SASL server on another host", "gostfix:\ninet:auth.example.com:7001\n", ports, true},
		{"lmtp", "lmtp:inet:127.0.0.1:65202\nsmtpd\n", ports + port("65202"), true},
		{"lmtp doesn't listen", "lmtp:inet:127.0.0.1:65202\nsmtpd\n", ports, false},
		{"similar port", "lmtp:inet:127.0.0.1:65202\nsmtpd\n", ports + port("652020"), false},
		{"other port", "lmtp:inet:127.0.0.1:7000\nsmtpd\n", ports + port("65202"), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEntrypoint(t)
			e.write("postfix-settings", tt.postfix, 0644)
			e.write("bin/postconf", stub+"cat "+filepath.Join(e.root, "postfix-settings")+"\n", 0755)
			e.write("listening", tt.listening, 0644)
			e.write("bin/netstat", stub+"cat "+filepath.Join(e.root, "listening")+"\n", 0755)
			log, code := e.run("0", "healthcheck")
			if (code == 0) != tt.healthy {
				t.Errorf("exit code %d, healthy: %v", code, tt.healthy)
			}
			for _, line := range log {
				if !strings.HasPrefix(line, "netstat ") && line != "postconf -hx virtual_transport smtpd_sasl_path" {
					t.Errorf("the check runs %q", line)
				}
			}
		})
	}
	dockerfile, err := os.ReadFile("gostfix.Dockerfile")
	if err != nil || !strings.Contains(string(dockerfile), "CMD /entrypoint.sh healthcheck") {
		t.Errorf("the image doesn't use the check, %v", err)
	}
}

// The version can be asked whatever is wrong with configuration, data or database.
func TestVersionOfEntrypoint(t *testing.T) {
	for _, args := range [][]string{{"manage", "version"}, {"manage", "version", "-json"}} {
		e := newEntrypoint(t)
		if err := os.RemoveAll(filepath.Join(e.root, "config")); err != nil {
			t.Fatal(err)
		}
		before := e.mail()
		log, code := e.run("3", args...)
		if want := "gostfixmanage " + strings.Join(args[1:], " "); code != 0 || len(log) != 1 || log[0] != want {
			t.Errorf("exit %d, ran %q, want only %q", code, log, want)
		}
		if e.mail() != before {
			t.Error("/postfix was changed")
		}
	}
}
