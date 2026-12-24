package wizard

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

// Change tells what happened to a configuration file since it was written.
type Change int

const (
	Unchanged Change = iota // it is what would be written now
	Replace                 // written by the wizard, a new version needs another one
	KeepUser                // changed by hand, the new version needs nothing new
	Conflict                // changed by hand, or unknown, and the new version differs
)

// Hash returns the value that is recorded for a file.
func Hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Compare returns the change of a file, recorded is the hash of what was written
// last, or empty.
func Compare(found, rendered []byte, recorded string) Change {
	if bytes.Equal(found, rendered) {
		return Unchanged
	}
	if recorded == "" {
		return Conflict
	}
	if Hash(found) == recorded {
		return Replace
	}
	if Hash(rendered) == recorded {
		return KeepUser
	}
	return Conflict
}

// Selection is what an update does with the planned files. The lists have paths.
type Selection struct {
	Files []File   // to be written
	Kept  []string // changed by hand, they stay
	New   []string // written next to a kept file, as NAME.new
	Lost  []string // changed by hand but unusable now, they are only in the backup
	// Rendered has the hashes of the planned files that aren't written, because
	// those of a hand-written installation do the same.
	Rendered map[string]string
}

type generatedFile struct {
	path   string
	render func(Options) ([]byte, error)
	check  func(got, want []byte) error // of a found file and the rendered one
}

// generatedFiles are rendered from the answers, and checked if they were changed.
var generatedFiles = []generatedFile{
	{"config/main.ini", RenderMainIni, checkMainIni},
	{"config/gostfix.json", RenderServiceConfig, checkServiceConfig},
	{"config/main.cf", RenderPostfixMain, checkMainCF},
	{"config/master.cf", RenderPostfixMaster, checkMasterCF},
	{composeFile, RenderCompose, checkCompose},
}

// Recorded returns old with the hashes of the configuration files among files.
func Recorded(old map[string]string, files []File) map[string]string {
	hashes := maps.Clone(old)
	if hashes == nil {
		hashes = map[string]string{}
	}
	for _, generated := range generatedFiles {
		for _, f := range files {
			if f.Path == generated.path {
				hashes[f.Path] = Hash(f.Data)
			}
		}
	}
	return hashes
}

// Matching returns the planned files that are in the data directory already.
func (i Inspection) Matching(files []File) []File {
	var matching []File
	for _, f := range files {
		if found, err := os.ReadFile(filepath.Join(i.Options.DataDir, f.Path)); err == nil && bytes.Equal(found, f.Data) {
			matching = append(matching, f)
		}
	}
	return matching
}

// Select returns the planned files that a run writes, without the state. Files
// changed by hand stay if they still work and the answers for them are the same.
func (i Inspection) Select(files []File) Selection {
	var s Selection
	for _, f := range files {
		if f.Path == stateFile {
			continue
		}
		index := slices.IndexFunc(generatedFiles, func(g generatedFile) bool { return g.path == f.Path })
		if index < 0 {
			s.Files = append(s.Files, f)
			continue
		}
		generated := generatedFiles[index]
		found, err := os.ReadFile(filepath.Join(i.Options.DataDir, f.Path))
		if err != nil {
			s.Files = append(s.Files, f)
			continue
		}
		if i.Adoption != nil {
			s.adopt(i.Options, generated, f, found)
			continue
		}
		change := Compare(found, f.Data, i.Options.Generated[f.Path])
		if !i.StateOK {
			// The answers may be other ones, so nothing that was found can stay.
			s.Files = append(s.Files, f)
			if change != Unchanged {
				s.Lost = append(s.Lost, f.Path)
			}
			continue
		}
		old, err := generated.render(i.Options)
		if err == nil && change == Conflict && i.Options.Generated[f.Path] == "" && bytes.Equal(found, old) {
			// Installed before the hashes were recorded, but this is what the
			// wizard wrote for the old answers.
			change = Replace
		}
		// Both are from this version, so only the answers can make a difference.
		// The checks don't notice all of them, for example another port.
		answered := err != nil || !bytes.Equal(old, f.Data)
		switch {
		case change == Unchanged:
		case change == Replace:
			s.Files = append(s.Files, f)
		case answered || generated.check(found, f.Data) != nil:
			s.Files = append(s.Files, f)
			s.Lost = append(s.Lost, f.Path)
		default:
			s.Kept = append(s.Kept, f.Path)
			if change == Conflict {
				f.Path += ".new"
				s.Files = append(s.Files, f)
				s.New = append(s.New, f.Path)
			}
		}
	}
	return s
}

// adopt keeps a hand-written file if it does the same as the one of the wizard,
// but never compose.yaml: the other files are only used with the right one.
func (s *Selection) adopt(found Options, generated generatedFile, f File, data []byte) {
	if bytes.Equal(data, f.Data) {
		return
	}
	old, err := generated.render(found)
	if f.Path != composeFile && err == nil && bytes.Equal(old, f.Data) && generated.check(data, f.Data) == nil {
		s.Kept = append(s.Kept, f.Path)
		if s.Rendered == nil {
			s.Rendered = map[string]string{}
		}
		s.Rendered[f.Path] = Hash(f.Data)
		return
	}
	s.Files = append(s.Files, f)
	s.Lost = append(s.Lost, f.Path)
}
