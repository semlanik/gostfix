package wizard

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v4"
)

// foundService is a service as a user may write it: most fields have several
// notations.
type foundService struct {
	Image       string `yaml:"image"`
	Hostname    string `yaml:"hostname"`
	Entrypoint  any    `yaml:"entrypoint"`
	Environment any    `yaml:"environment"`
	ExtraHosts  any    `yaml:"extra_hosts"`
	Ports       []any  `yaml:"ports"`
	Secrets     []any  `yaml:"secrets"`
	Volumes     []any  `yaml:"volumes"`
	DependsOn   any    `yaml:"depends_on"`
}

// readCompose reads a compose.yaml that may have been changed by hand, in the
// notation of RenderCompose. It only has the services of the wizard and what
// checkCompose needs of them.
func readCompose(data []byte) (composeDoc, error) {
	var found struct {
		Name     string                   `yaml:"name"`
		Services map[string]yaml.Node     `yaml:"services"`
		Secrets  map[string]secretFileDoc `yaml:"secrets"`
	}
	if err := yaml.Unmarshal(data, &found); err != nil {
		return composeDoc{}, err
	}
	doc := composeDoc{Name: found.Name, Services: map[string]serviceDoc{}, Secrets: found.Secrets}
	for _, name := range []string{serviceGostfix, serviceMongo, serviceCertbot} {
		node, ok := found.Services[name]
		if !ok {
			continue
		}
		var s foundService
		if err := node.Decode(&s); err != nil {
			return composeDoc{}, fmt.Errorf("service %s: %w", name, err)
		}
		service := s.normalize()
		var err error
		if service.Entrypoint, err = command(s.Entrypoint); err != nil {
			return composeDoc{}, fmt.Errorf("service %s: entrypoint: %w", name, err)
		}
		doc.Services[name] = service
	}
	return doc, nil
}

func (s foundService) normalize() serviceDoc {
	doc := serviceDoc{
		Image: s.Image, Hostname: s.Hostname,
		Environment: stringMap(s.Environment, "="), DependsOn: map[string]conditionDoc{},
	}
	for host, address := range stringMap(s.ExtraHosts, "=") {
		if address != "" {
			host += ":" + address
		}
		doc.ExtraHosts = append(doc.ExtraHosts, host)
	}
	for service := range stringMap(s.DependsOn, "=") {
		doc.DependsOn[service] = conditionDoc{}
	}
	for _, port := range s.Ports {
		doc.Ports = append(doc.Ports, portText(port))
	}
	for _, secret := range s.Secrets {
		name := text(secret)
		if long, ok := secret.(map[string]any); ok {
			name = text(long["source"])
			if target := text(long["target"]); target != "" && target != name {
				name += " as " + target
			}
		}
		doc.Secrets = append(doc.Secrets, name)
	}
	for _, volume := range s.Volumes {
		doc.Volumes = append(doc.Volumes, volumeOf(volume))
	}
	return doc
}

func text(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func stringList(v any) []string {
	switch v := v.(type) {
	case nil:
		return nil
	case []any:
		var list []string
		for _, item := range v {
			list = append(list, text(item))
		}
		return list
	}
	return []string{text(v)}
}

// command returns nil only if the command of the image is used: an empty list or
// text replaces it by nothing.
func command(v any) ([]string, error) {
	switch v := v.(type) {
	case nil:
		return nil, nil
	case string:
		return splitCommand(v)
	}
	return append([]string{}, stringList(v)...), nil
}

// splitCommand splits text into arguments like a shell, without expanding anything.
func splitCommand(s string) ([]string, error) {
	args := []string{}
	var arg strings.Builder
	var quote rune
	inArg, escaped := false, false
	for _, c := range s {
		switch {
		case escaped:
			// In double quotes a backslash only protects some characters.
			if quote == '"' && !strings.ContainsRune("\"\\$`\n", c) {
				arg.WriteRune('\\')
			}
			if c != '\n' {
				arg.WriteRune(c)
			}
			escaped = false
		case c == '\\' && quote != '\'':
			escaped, inArg = true, true
		case quote != 0 && c == quote:
			quote = 0
		case quote != 0:
			arg.WriteRune(c)
		case c == '\'' || c == '"':
			quote, inArg = c, true
		case unicode.IsSpace(c):
			if inArg {
				args = append(args, arg.String())
				arg.Reset()
			}
			inArg = false
		default:
			arg.WriteRune(c)
			inArg = true
		}
	}
	if quote != 0 || escaped {
		return nil, fmt.Errorf("unfinished quote or backslash in %q", s)
	}
	if inArg {
		args = append(args, arg.String())
	}
	return args, nil
}

// stringMap reads a mapping or a list of "key=value".
func stringMap(v any, separator string) map[string]string {
	m := map[string]string{}
	if mapping, ok := v.(map[string]any); ok {
		for key, value := range mapping {
			m[key] = text(value)
		}
		return m
	}
	for _, item := range stringList(v) {
		key, value, _ := strings.Cut(item, separator)
		m[key] = value
	}
	return m
}

func portText(v any) string {
	long, ok := v.(map[string]any)
	if !ok {
		return strings.TrimSuffix(text(v), "/tcp")
	}
	port := text(long["target"])
	if published := text(long["published"]); published != "" {
		port = published + ":" + port
		if address := text(long["host_ip"]); address != "" {
			if strings.Contains(address, ":") {
				address = "[" + address + "]"
			}
			port = address + ":" + port
		}
	}
	if protocol := text(long["protocol"]); protocol != "" && protocol != "tcp" {
		port += "/" + protocol
	}
	return port
}

func volumeOf(v any) volumeDoc {
	if long, ok := v.(map[string]any); ok {
		return volumeDoc{
			Type: text(long["type"]), Source: text(long["source"]), Target: text(long["target"]), ReadOnly: long["read_only"] == true,
		}
	}
	// SOURCE:TARGET[:OPTION,...]
	source, rest, ok := strings.Cut(text(v), ":")
	if !ok {
		return volumeDoc{Type: "volume", Target: source}
	}
	target, options, _ := strings.Cut(rest, ":")
	volume := volumeDoc{Type: "volume", Source: source, Target: target}
	if strings.HasPrefix(source, ".") || strings.HasPrefix(source, "/") || strings.HasPrefix(source, "~") {
		volume.Type = "bind"
	}
	for _, option := range strings.Split(options, ",") {
		volume.ReadOnly = volume.ReadOnly || option == "ro"
	}
	return volume
}

// published returns where a port in the notation of portText is reachable, or
// false if that isn't fixed.
func published(port string) (hostPort, bool) {
	i := strings.LastIndex(port, ":")
	if i < 0 {
		return hostPort{}, false
	}
	address, number := "", port[:i]
	if i := strings.LastIndex(number, ":"); i >= 0 {
		address, number = strings.Trim(number[:i], "[]"), number[i+1:]
	}
	if ip := net.ParseIP(address); ip != nil && ip.IsUnspecified() {
		address = ""
	}
	n, err := strconv.Atoi(number)
	return hostPort{address, n}, err == nil
}
