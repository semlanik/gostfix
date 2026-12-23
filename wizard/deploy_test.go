package wizard

import (
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

var errCommand = errors.New("command failed")

type recordingRunner struct {
	commands [][]string
	lines    []string // the same as text
	stdin    []string
	run      func(string, io.Reader, io.Writer) error
}

func (r *recordingRunner) Run(_ context.Context, stdin io.Reader, out io.Writer, name string, args ...string) error {
	line := strings.Join(append([]string{name}, args...), " ")
	r.lines = append(r.lines, line)
	r.commands = append(r.commands, append([]string{name}, args...))
	var b []byte
	var err error
	if stdin != nil {
		b, err = io.ReadAll(stdin)
	}
	if err != nil {
		return err
	}
	r.stdin = append(r.stdin, string(b))
	if r.run == nil {
		return nil
	}
	return r.run(line, bytes.NewReader(b), out)
}

func TestDetectCompose(t *testing.T) {
	type result struct {
		out string
		err error
	}
	tests := []struct {
		name    string
		results map[string]result
		want    []string
		wantErr error
		calls   int
	}{
		{"plugin", map[string]result{"docker compose version --short": {out: "2.24.0\n"}, "docker info": {}}, []string{"docker", "compose"}, nil, 2},
		{"standalone", map[string]result{"docker compose version --short": {err: errCommand}, "docker-compose version --short": {out: " v2.24.0 \n"}, "docker info": {}}, []string{"docker-compose"}, nil, 3},
		{"old standalone", map[string]result{"docker compose version --short": {err: errCommand}, "docker-compose version --short": {out: " v1.29.0\n"}}, nil, ErrNoCompose, 2},
		{"missing", map[string]result{"docker compose version --short": {err: errCommand}, "docker-compose version --short": {err: errCommand}}, nil, ErrNoCompose, 2},
		{"no daemon", map[string]result{"docker compose version --short": {out: "2.24.0"}, "docker info": {err: errCommand}}, []string{"docker", "compose"}, ErrNoDaemon, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &recordingRunner{run: func(line string, _ io.Reader, out io.Writer) error {
				res := tt.results[line]
				if out != nil {
					_, _ = io.WriteString(out, res.out)
				}
				return res.err
			}}
			got, err := DetectCompose(context.Background(), r)
			if !reflect.DeepEqual(got, tt.want) || !errors.Is(err, tt.wantErr) {
				t.Fatalf("DetectCompose() = %v, %v; want %v, %v", got, err, tt.want, tt.wantErr)
			}
			if len(r.lines) != tt.calls {
				t.Fatalf("commands = %v; want %d calls", r.lines, tt.calls)
			}
		})
	}
}

func TestSteps(t *testing.T) {
	t.Run("container letsencrypt extras", func(t *testing.T) {
		o := testOptions(t)
		o.Cert = CertOptions{Mode: CertLetsEncrypt, Email: "admin@example.com", Staging: true}
		o.User.ExtraEmails = []string{"bob@example.com", "carol@example.com"}
		want := []Step{
			{Title: "Stop certificate renewal", Args: []string{"stop", "certbot"}, Optional: true},
			{Title: "Request the Let's Encrypt certificate", Args: []string{
				"run", "--rm", "--service-ports", "--entrypoint", "certbot", "certbot", "certonly",
				"--standalone", "--non-interactive", "--agree-tos", "--keep-until-expiring", "-m",
				"admin@example.com", "--cert-name", "mail.example.com-staging", "-d", "mail.example.com", "--staging",
			}},
			{Title: "Start MongoDB", Args: []string{"up", "-d", "--wait", "mongo"}},
			{Title: "Create the default user", Args: []string{
				"run", "--rm", "-T", "gostfix", "manage", "user", "add", "alice@example.com",
				"-password-stdin", "-update-existing", "-full-name", "Alice A",
			}, Stdin: "alice-password\n"},
			{Title: "Add mailbox bob@example.com", Args: []string{
				"run", "--rm", "-T", "gostfix", "manage", "email", "add", "alice@example.com", "bob@example.com", "-skip-existing",
			}},
			{Title: "Add mailbox carol@example.com", Args: []string{
				"run", "--rm", "-T", "gostfix", "manage", "email", "add", "alice@example.com", "carol@example.com", "-skip-existing",
			}},
			{Title: "Start all services", Args: []string{"up", "-d", "--wait", "--force-recreate", "--remove-orphans"}},
		}
		if got := Steps(o); !reflect.DeepEqual(got, want) {
			t.Fatalf("Steps() = %#v; want %#v", got, want)
		}
	})
	t.Run("external selfsigned existing user", func(t *testing.T) {
		o := testOptions(t)
		o.Mongo.Mode = MongoExternal
		o.Mongo.Host = "mongo.example.com"
		o.Mongo.Port = 27017
		o.MarkUserCreated()
		want := []Step{{Title: "Start all services", Args: []string{
			"up", "-d", "--wait", "--force-recreate", "--remove-orphans",
		}}}
		if got := Steps(o); !reflect.DeepEqual(got, want) {
			t.Fatalf("Steps() = %#v; want %#v", got, want)
		}
	})
}

func TestStepsVariants(t *testing.T) {
	commands := func(o Options) string {
		var lines []string
		for _, step := range Steps(o) {
			lines = append(lines, strings.Join(step.Args, " "))
		}
		return strings.Join(lines, "\n")
	}

	o := testOptions(t)
	o.Cert = CertOptions{Mode: CertLetsEncrypt, Email: "admin@example.com", AgreeTOS: true}
	if got := commands(o); strings.Contains(got, "staging") || !strings.Contains(got, "--cert-name mail.example.com -d mail.example.com") {
		t.Errorf("production certificate:\n%s", got)
	}

	o = testOptions(t)
	o.User.FullName = ""
	if got := commands(o); strings.Contains(got, "-full-name") || !strings.Contains(got, "user add") {
		t.Errorf("no full name:\n%s", got)
	}

	o = deployOptions(t)
	o.MarkUserCreated()
	if got := commands(o); strings.Contains(got, "user add") || !strings.Contains(got, "email add alice@example.com info@example.com") {
		t.Errorf("new mailbox of an existing user:\n%s", got)
	}
}

func deployOptions(t *testing.T) Options {
	o := testOptions(t)
	o.MailboxMode = MailboxMultiple
	o.User.ExtraEmails = []string{"info@example.com"}
	return o
}

func TestManualCommands(t *testing.T) {
	o := deployOptions(t)
	o.DataDir = "/srv/it's mail"
	commands := ManualCommands(nil, o)
	if len(commands) != 1+len(Steps(o)) {
		t.Fatalf("commands = %q", commands)
	}
	if !strings.HasPrefix(commands[0], "docker build -t gostfix:local -f ") {
		t.Errorf("the first command is %q", commands[0])
	}
	for _, command := range commands[1:] {
		if !strings.HasPrefix(command, `docker compose --project-directory '/srv/it'\''s mail' `) {
			t.Errorf("command = %q", command)
		}
	}
	all := strings.Join(commands, "\n")
	if strings.Contains(all, "-password-stdin") || strings.Contains(all, o.User.Password) {
		t.Errorf("the commands must ask for the password:\n%s", all)
	}
	if !strings.Contains(all, "run --rm gostfix manage user add alice@example.com -update-existing -full-name 'Alice A'") {
		t.Errorf("no interactive user creation:\n%s", all)
	}

	if commands := ManualCommands([]string{"docker-compose"}, o); !strings.HasPrefix(commands[1], "docker-compose --project-directory ") {
		t.Errorf("command = %q", commands[1])
	}
}
