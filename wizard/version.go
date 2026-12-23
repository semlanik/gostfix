package wizard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	labelVersion  = "org.gostfix.version"
	labelRevision = "org.gostfix.revision"
	labelFormat   = "org.gostfix.format"
)

// Build identifies a gostfix.
type Build struct {
	Version  string `json:"version,omitempty"`
	Revision string `json:"revision,omitempty"` // "" is unknown, "abc1234+" has uncommitted changes
	Format   int    `json:"format,omitempty"`   // of the data, 0 is unknown
}

func (b Build) String() string {
	if b.Version == "" {
		return "unknown"
	}
	if b.Revision != "" {
		return fmt.Sprintf("%s (%s)", b.Version, b.Revision)
	}
	return b.Version
}

// Known tells whether equal builds are the same program.
func (b Build) Known() bool {
	return b.Version != "" && b.Revision != "" && !strings.HasSuffix(b.Revision, "+")
}

// DataFormat returns 1 if the format is unknown: everything newer has it.
func (b Build) DataFormat() int {
	if b.Format == 0 {
		return 1
	}
	return b.Format
}

// SourceBuild describes what would be built from sourceDir.
func SourceBuild(ctx context.Context, r Runner, sourceDir string) (Build, error) {
	version, format, err := parseVersion(filepath.Join(sourceDir, "common", "version.go"))
	if err != nil {
		return Build{}, err
	}

	var out bytes.Buffer
	err = r.Run(ctx, nil, &out, "git", "-C", sourceDir, "rev-parse", "--short=12", "HEAD")
	revision := ""
	if err == nil {
		revision = strings.TrimSpace(out.String())
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return Build{}, ctxErr
	}

	out.Reset()
	err = r.Run(ctx, nil, &out, "git", "-C", sourceDir, "status", "--porcelain", "--untracked-files=no")
	if ctxErr := ctx.Err(); ctxErr != nil {
		return Build{}, ctxErr
	}
	if revision != "" && (err != nil || strings.TrimSpace(out.String()) != "") {
		revision += "+"
	}

	return Build{Version: version, Revision: revision, Format: format}, nil
}

// ImageBuild reads the labels of image. An image without them gives the zero Build.
func ImageBuild(ctx context.Context, r Runner, image string) (Build, error) {
	format := fmt.Sprintf(`{{index .Config.Labels %q}}|{{index .Config.Labels %q}}|{{index .Config.Labels %q}}`, labelVersion, labelRevision, labelFormat)
	var out bytes.Buffer
	err := r.Run(ctx, nil, &out, "docker", "image", "inspect", "--format", format, image)
	if err != nil {
		return Build{}, fmt.Errorf("docker image inspect: %w: %s", err, strings.TrimSpace(out.String()))
	}

	fields := strings.Split(strings.TrimSpace(out.String()), "|")
	if len(fields) != 3 {
		return Build{}, fmt.Errorf("unexpected docker image inspect output %q", strings.TrimSpace(out.String()))
	}
	if fields[0] == "" {
		return Build{}, nil
	}

	dataFormat := 0
	if fields[2] != "" {
		dataFormat, err = strconv.Atoi(fields[2])
		if err != nil || dataFormat < 1 {
			return Build{}, fmt.Errorf("invalid data format %q", fields[2])
		}
	}
	return Build{Version: fields[0], Revision: fields[1], Format: dataFormat}, nil
}

// ImageID returns "" if there is no such image.
func ImageID(ctx context.Context, r Runner, image string) (string, error) {
	var out bytes.Buffer
	err := r.Run(ctx, nil, &out, "docker", "image", "inspect", "--format", "{{.Id}}", image)
	if err == nil {
		return strings.TrimSpace(out.String()), nil
	}
	if checkErr := CheckDocker(ctx, r); checkErr != nil {
		return "", checkErr
	}
	return "", nil
}

func TagImage(ctx context.Context, r Runner, id, tag string) error {
	var out bytes.Buffer
	if err := r.Run(ctx, nil, &out, "docker", "tag", id, tag); err != nil {
		return fmt.Errorf("docker tag: %w: %s", err, strings.TrimSpace(out.String()))
	}
	return nil
}

func UntagImage(ctx context.Context, r Runner, tag string) error {
	var out bytes.Buffer
	if err := r.Run(ctx, nil, &out, "docker", "image", "rm", tag); err != nil {
		return fmt.Errorf("docker image rm: %w: %s", err, strings.TrimSpace(out.String()))
	}
	return nil
}

// parseVersion reads the constants of common/version.go.
func parseVersion(path string) (version string, format int, err error) {
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		return "", 0, err
	}

	format = 1
	versionFound := false
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			valueSpec, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range valueSpec.Names {
				if name.Name != "Version" && name.Name != "DataFormat" {
					continue
				}
				if i >= len(valueSpec.Values) {
					return "", 0, fmt.Errorf("invalid %s constant", name.Name)
				}
				literal, ok := valueSpec.Values[i].(*ast.BasicLit)
				if name.Name == "Version" {
					if !ok || literal.Kind != token.STRING {
						return "", 0, errors.New("invalid Version constant")
					}
					version, err = strconv.Unquote(literal.Value)
					if err != nil {
						return "", 0, fmt.Errorf("invalid Version constant: %w", err)
					}
					versionFound = true
					continue
				}
				if !ok || literal.Kind != token.INT {
					return "", 0, errors.New("invalid DataFormat constant")
				}
				format, err = strconv.Atoi(literal.Value)
				if err != nil || format < 1 {
					return "", 0, errors.New("invalid DataFormat constant")
				}
			}
		}
	}
	if !versionFound {
		return "", 0, errors.New("missing Version constant")
	}
	return version, format, nil
}
