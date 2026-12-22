package wizard

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// otherNotation rewrites the services to the other notations of compose.
func otherNotation(t *testing.T, data []byte) []byte {
	t.Helper()
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	for _, s := range doc["services"].(map[string]any) {
		service := s.(map[string]any)
		if environment, ok := service["environment"].(map[string]any); ok {
			var list []any
			for key, value := range environment {
				list = append(list, key+"="+value.(string))
			}
			service["environment"] = list
		}
		if entrypoint, ok := service["entrypoint"].([]any); ok {
			var quoted []string
			for _, arg := range entrypoint {
				quoted = append(quoted, "'"+strings.ReplaceAll(arg.(string), "'", `'\''`)+"'")
			}
			service["entrypoint"] = strings.Join(quoted, " ")
		}
		if dependencies, ok := service["depends_on"].(map[string]any); ok {
			var list []any
			for name := range dependencies {
				list = append(list, name)
			}
			service["depends_on"] = list
		}
		if hosts, ok := service["extra_hosts"].([]any); ok {
			mapping := map[string]any{}
			for _, host := range hosts {
				name, address, _ := strings.Cut(host.(string), ":")
				mapping[name] = address
			}
			service["extra_hosts"] = mapping
		}
		if ports, ok := service["ports"].([]any); ok {
			for i, port := range ports {
				published, target, _ := strings.Cut(port.(string), ":")
				ports[i] = map[string]any{"target": target, "published": published, "protocol": "tcp"}
			}
		}
		if secrets, ok := service["secrets"].([]any); ok {
			for i, secret := range secrets {
				secrets[i] = map[string]any{"source": secret}
			}
		}
		for i, v := range service["volumes"].([]any) {
			volume := v.(map[string]any)
			short := volume["source"].(string) + ":" + volume["target"].(string)
			if volume["read_only"] == true {
				short += ":ro"
			}
			service["volumes"].([]any)[i] = short
		}
	}
	doc["services"].(map[string]any)["other"] = map[string]any{"image": "x", "environment": []any{"TZ=UTC"}, "volumes": []any{"a:/b"}}
	changed, err := yaml.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return changed
}

func TestCheckComposeOtherNotations(t *testing.T) {
	external := testOptions(t)
	external.Mongo = MongoOptions{Mode: MongoExternal, Host: "localhost", Port: 27017}
	external.Cert = CertOptions{Mode: CertLetsEncrypt, Email: "a@example.org", AgreeTOS: true}
	for _, o := range []Options{testOptions(t), external} {
		want, err := RenderCompose(o)
		if err != nil {
			t.Fatal(err)
		}
		got := otherNotation(t, want)
		if err := checkCompose(got, want); err != nil {
			t.Errorf("%v\n%s", err, got)
		}
		// They are compared, not only accepted.
		for _, change := range [][2]string{{"TLS_CERT=", "TLS_CERT=/x"}, {":/config:ro", ":/config"}, {"target: \"25\"", "target: \"26\""}, {"source: dbuser", "source: x"}} {
			broken := strings.Replace(string(got), change[0], change[1], 1)
			if broken == string(got) || checkCompose([]byte(broken), want) == nil {
				t.Errorf("%q was accepted instead of %q", change[1], change[0])
			}
		}
	}
}

func TestReadComposeVolumes(t *testing.T) {
	for in, want := range map[any]volumeDoc{
		"./a:/b":      {Type: "bind", Source: "./a", Target: "/b"},
		"/a:/b:z,ro":  {Type: "bind", Source: "/a", Target: "/b", ReadOnly: true},
		"named:/b:rw": {Type: "volume", Source: "named", Target: "/b"},
		"/anonymous":  {Type: "volume", Target: "/anonymous"},
	} {
		if got := volumeOf(in); got != want {
			t.Errorf("volumeOf(%v) = %+v, want %+v", in, got, want)
		}
	}
	if got := []string{portText(8080), portText("1:25/tcp"), portText("1:25/udp")}; !slices.Equal(got, []string{"8080", "1:25", "1:25/udp"}) {
		t.Errorf("ports = %q", got)
	}
}

func TestCheckComposeEntrypoint(t *testing.T) {
	want, err := RenderCompose(testOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	for entrypoint, ok := range map[string]bool{"": true, "null": true, "[]": false, `""`: false, "/other": false, `"/entrypoint.sh '"`: false} {
		got := strings.Replace(string(want), "    gostfix:\n", "    gostfix:\n        entrypoint: "+entrypoint+"\n", 1)
		if got == string(want) {
			t.Fatal("no service gostfix")
		}
		if err := checkCompose([]byte(got), want); (err == nil) != ok {
			t.Errorf("entrypoint %q: %v", entrypoint, err)
		}
	}
}

func TestSplitCommand(t *testing.T) {
	for in, want := range map[string][]string{
		"":                       {},
		"  a  b\n c ":            {"a", "b", "c"},
		`sh -c 'a "b" \c'`:       {"sh", "-c", `a "b" \c`},
		`sh -c "a \"b\" \$x \c"`: {"sh", "-c", `a "b" $x \c`},
		`a\ b'c'"d" ''`:          {"a bcd", ""},
	} {
		if got, err := splitCommand(in); err != nil || !slices.Equal(got, want) {
			t.Errorf("splitCommand(%q) = %q, %v, want %q", in, got, err, want)
		}
	}
	for _, in := range []string{`a 'b`, `a "b`, `a "b\"`, `a \`} {
		if got, err := splitCommand(in); err == nil {
			t.Errorf("splitCommand(%q) = %q, want an error", in, got)
		}
	}
}

func TestInspectUnfinishedEntrypoint(t *testing.T) {
	o := installed(t, nil)
	replaceInFile(t, filepath.Join(o.DataDir, composeFile), "    gostfix:\n", "    gostfix:\n        entrypoint: sh -c 'x\n")
	i := inspect(t, o.DataDir)
	if len(i.Problems) != 1 || i.Problems[0].Path != composeFile || !slices.Contains(i.Actions(), ActionRestore) {
		t.Errorf("problems = %+v, actions = %v", i.Problems, i.Actions())
	}
	files, err := Plan(i.Options, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(i.Repair(files), func(f File) bool { return f.Path == composeFile }) {
		t.Error("compose.yaml isn't repaired")
	}
}
