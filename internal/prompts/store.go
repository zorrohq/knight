package prompts

import (
	"bytes"
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/template"
)

//go:embed defaults/*.md
var defaultsFS embed.FS

// names is the fixed, ordered list of valid template names.
var names = []string{"system", "plan", "continuation", "followup", "claude-orchestrator"}

// nameToFile maps a template Name to its file name, both in the embedded
// defaults and in a Store's directory.
var nameToFile = map[string]string{
	"system":              "system.md",
	"plan":                "plan.md",
	"continuation":        "continuation.md",
	"followup":            "followup.md",
	"claude-orchestrator": "claude-orchestrator.md",
}

// Names returns the valid template names, in a fixed order.
func Names() []string {
	out := make([]string, len(names))
	copy(out, names)
	return out
}

// Info describes one prompt template on disk.
type Info struct {
	Name     string
	Path     string
	Modified bool // differs from the embedded default
}

// Store manages the editable prompt templates materialized under a
// directory (normally config.Paths.PromptsDir()).
type Store struct {
	dir string
}

// NewStore returns a Store rooted at promptsDir.
func NewStore(promptsDir string) *Store {
	return &Store{dir: promptsDir}
}

func filename(name string) (string, error) {
	f, ok := nameToFile[name]
	if !ok {
		return "", fmt.Errorf("unknown prompt template %q — valid names: %s", name, strings.Join(names, ", "))
	}
	return f, nil
}

func defaultContent(name string) ([]byte, error) {
	f, err := filename(name)
	if err != nil {
		return nil, err
	}
	data, err := defaultsFS.ReadFile("defaults/" + f)
	if err != nil {
		return nil, fmt.Errorf("reading embedded default for %q: %w", name, err)
	}
	return data, nil
}

// Path returns the on-disk path for name, for `knight prompts edit`.
func (s *Store) Path(name string) (string, error) {
	f, err := filename(name)
	if err != nil {
		return "", err
	}
	return filepath.Join(s.dir, f), nil
}

// Ensure writes any MISSING template files from embedded defaults. Files
// that already exist (possibly user-edited) are never overwritten. Called
// by init and watch startup.
func (s *Store) Ensure() error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("creating prompts directory %s: %w — check filesystem permissions", s.dir, err)
	}
	for _, name := range names {
		path, err := s.Path(name)
		if err != nil {
			return err
		}
		if _, err := os.Stat(path); err == nil {
			continue // already exists — never overwrite a user-edited file
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("checking prompt template %s: %w", path, err)
		}

		content, err := defaultContent(name)
		if err != nil {
			return err
		}
		if err := os.WriteFile(path, content, 0o644); err != nil {
			return fmt.Errorf("writing prompt template %s: %w — check filesystem permissions", path, err)
		}
	}
	return nil
}

// List reports every template's on-disk path and whether its contents
// differ from the embedded default (Modified). A template that hasn't been
// materialized to disk yet is reported with Modified=false.
func (s *Store) List() ([]Info, error) {
	infos := make([]Info, 0, len(names))
	for _, name := range names {
		path, err := s.Path(name)
		if err != nil {
			return nil, err
		}
		info := Info{Name: name, Path: path}

		data, err := os.ReadFile(path)
		switch {
		case err == nil:
			def, derr := defaultContent(name)
			if derr != nil {
				return nil, derr
			}
			info.Modified = !bytes.Equal(data, def)
		case os.IsNotExist(err):
			// Not materialized yet — leave Modified at its zero value.
		default:
			return nil, fmt.Errorf("reading prompt template %s: %w", path, err)
		}

		infos = append(infos, info)
	}
	return infos, nil
}

// Render parses and executes the named template against data.
//
// It reads the on-disk file if present, so user edits take effect. If the
// file hasn't been materialized yet (Ensure wasn't run, or it was deleted),
// Render falls back to the embedded default rather than failing — Ensure is
// expected to have created it, so a missing file is not itself a user
// error. A template syntax or execution error in an ON-DISK file IS a hard
// error naming the file and suggesting `knight prompts reset`, since
// silently falling back to the default in that case would hide a broken
// template from the user and run the job against the wrong prompt.
func (s *Store) Render(name string, data any) (string, error) {
	path, err := s.Path(name)
	if err != nil {
		return "", err
	}

	raw, err := os.ReadFile(path)
	onDisk := true
	switch {
	case err == nil:
		// use on-disk content
	case os.IsNotExist(err):
		onDisk = false
		raw, err = defaultContent(name)
		if err != nil {
			return "", err
		}
	default:
		return "", fmt.Errorf("reading prompt template %s: %w", path, err)
	}

	tmpl, err := template.New(name).Parse(string(raw))
	if err != nil {
		if onDisk {
			return "", fmt.Errorf("parsing prompt template %s: %w — fix the template or run 'knight prompts reset %s'", path, err, name)
		}
		return "", fmt.Errorf("parsing embedded default prompt template %q: %w", name, err)
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		if onDisk {
			return "", fmt.Errorf("rendering prompt template %s: %w — fix the template or run 'knight prompts reset %s'", path, err, name)
		}
		return "", fmt.Errorf("rendering embedded default prompt template %q: %w", name, err)
	}
	return buf.String(), nil
}

// Reset overwrites the on-disk file for name with the embedded default,
// discarding any edits.
func (s *Store) Reset(name string) error {
	path, err := s.Path(name)
	if err != nil {
		return err
	}
	content, err := defaultContent(name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("creating prompts directory %s: %w — check filesystem permissions", s.dir, err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		return fmt.Errorf("writing prompt template %s: %w — check filesystem permissions", path, err)
	}
	return nil
}
