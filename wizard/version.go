package wizard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"gostfix/internal/build"
)

const (
	labelVersion  = "org.gostfix.version"
	labelRevision = "org.gostfix.revision"
	labelFormat   = "org.gostfix.format"
)

// Build identifies a gostfix.
type Build = build.Build

// SourceBuild describes what would be built from sourceDir.
func SourceBuild(ctx context.Context, r Runner, sourceDir string) (Build, error) {
	version, format, err := parseVersion(filepath.Join(sourceDir, "internal", "build", "version.go"))
	if err != nil {
		return Build{}, err
	}

	var out bytes.Buffer
	err = git(ctx, r, &out, sourceDir, "rev-parse", "--short=12", "HEAD")
	revision := ""
	if err == nil {
		revision = strings.TrimSpace(out.String())
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return Build{}, ctxErr
	}
	if err != nil && exists(filepath.Join(sourceDir, ".git")) {
		// Without the commit later updates couldn't tell what is installed.
		return Build{}, fmt.Errorf("git can't tell the commit of %s: %w: %s", sourceDir, err, strings.TrimSpace(out.String()))
	}

	out.Reset()
	err = git(ctx, r, &out, sourceDir, "status", "--porcelain", "-z", "--untracked-files=all")
	if ctxErr := ctx.Err(); ctxErr != nil {
		return Build{}, ctxErr
	}
	if revision != "" && (err != nil || changesProgram(sourceDir, out.String())) {
		revision += "+"
	}

	return Build{Version: version, Revision: revision, Format: format}, nil
}

// git reads the source. It may belong to another user than the one of the
// wizard, git refuses that without the setting.
func git(ctx context.Context, r Runner, out io.Writer, sourceDir string, args ...string) error {
	safe, err := filepath.Abs(sourceDir)
	if err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(safe); err == nil {
		safe = real
	}
	return r.Run(ctx, nil, out, "git", append([]string{"-c", "safe.directory=" + safe, "-C", sourceDir}, args...)...)
}

// changesProgram tells whether something in the output of "git status -z" gets
// into the image. Changes of files that git knows always count.
func changesProgram(sourceDir, status string) bool {
	excluded := excludedDirs(sourceDir)
	for entry := range strings.SplitSeq(status, "\x00") {
		if entry == "" {
			continue
		}
		path, untracked := strings.CutPrefix(entry, "?? ")
		if !untracked {
			return true
		}
		first, _, below := strings.Cut(path, "/")
		if below && slices.Contains(excluded, first) {
			continue
		}
		switch {
		case path == "go.work", path == "docker/entrypoint.sh", strings.HasPrefix(path, "web/"),
			strings.HasSuffix(path, ".proto"), strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go"):
			return true
		}
	}
	return false
}

// excludedDirs returns the plain names in .dockerignore.
func excludedDirs(sourceDir string) []string {
	data, _ := os.ReadFile(filepath.Join(sourceDir, ".dockerignore"))
	var names []string
	for line := range strings.Lines(string(data)) {
		if name := strings.Trim(strings.TrimSpace(line), "/"); name != "" && !strings.ContainsAny(name, "*?[!#/\\") {
			names = append(names, name)
		}
	}
	return names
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

// parseVersion reads the constants of internal/build/version.go.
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
