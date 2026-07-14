package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveLoadDeleteSession_UnderCap(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	dir := t.TempDir()

	data := []byte(`{"type":"a"}` + "\n" + `{"type":"b"}` + "\n")
	if err := s.SaveSession(ctx, "acme/a#1", "pi-session-1.jsonl", data, dir); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}

	fileName, got, err := s.LoadSession(ctx, "acme/a#1", dir)
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if fileName != "pi-session-1.jsonl" {
		t.Errorf("fileName = %q, want pi-session-1.jsonl", fileName)
	}
	if !bytes.Equal(got, data) {
		t.Errorf("data = %q, want %q (unchanged, under cap)", got, data)
	}

	path := filepath.Join(dir, Slug("acme/a#1")+".jsonl")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat(%s): %v", path, err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("perm = %v, want 0600", info.Mode().Perm())
	}

	if err := s.DeleteSession(ctx, "acme/a#1", dir); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if _, _, err := s.LoadSession(ctx, "acme/a#1", dir); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound after delete", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("file at %s should be removed, stat err = %v", path, err)
	}

	// Deleting an already-missing session is not an error.
	if err := s.DeleteSession(ctx, "acme/a#1", dir); err != nil {
		t.Errorf("DeleteSession on missing session: %v", err)
	}
}

func TestLoadSession_NotFound(t *testing.T) {
	s := newTestStore(t)
	dir := t.TempDir()
	_, _, err := s.LoadSession(context.Background(), "no-such-issue", dir)
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestSaveSession_OverCap(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	dir := t.TempDir()

	line := `{"type":"tool_call","tool":"bash","text":"` + strings.Repeat("x", 80) + `"}`
	var buf bytes.Buffer
	lineCount := 0
	for buf.Len() <= sessionCapBytes {
		buf.WriteString(line)
		buf.WriteByte('\n')
		lineCount++
	}
	data := buf.Bytes()
	if len(data) <= sessionCapBytes {
		t.Fatalf("test data not large enough: %d bytes", len(data))
	}

	if err := s.SaveSession(ctx, "acme/a#1", "pi-session.jsonl", data, dir); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}

	_, got, err := s.LoadSession(ctx, "acme/a#1", dir)
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}

	if len(got) > sessionCapBytes {
		t.Fatalf("saved size %d exceeds cap %d", len(got), sessionCapBytes)
	}

	lines := bytes.Split(bytes.TrimSuffix(got, []byte("\n")), []byte("\n"))
	if len(lines) == 0 {
		t.Fatal("no lines in saved data")
	}

	var marker struct {
		Type         string `json:"type"`
		Note         string `json:"note"`
		DroppedLines int    `json:"dropped_lines"`
	}
	if err := json.Unmarshal(lines[0], &marker); err != nil {
		t.Fatalf("first line not valid JSON marker: %v (%q)", err, lines[0])
	}
	if marker.Type != "knight_truncation" {
		t.Errorf("marker.Type = %q, want knight_truncation", marker.Type)
	}
	if marker.DroppedLines <= 0 {
		t.Errorf("marker.DroppedLines = %d, want > 0", marker.DroppedLines)
	}

	kept := lines[1:]
	for i, l := range kept {
		if string(l) != line {
			t.Errorf("kept line %d is not a whole original line: %q", i, l)
		}
	}

	if marker.DroppedLines+len(kept) != lineCount {
		t.Errorf("dropped(%d) + kept(%d) = %d, want total original line count %d",
			marker.DroppedLines, len(kept), marker.DroppedLines+len(kept), lineCount)
	}
}

func TestSaveSession_UnderCapIsUntouched(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	dir := t.TempDir()

	data := []byte(`{"type":"one_line_no_trailing_newline"}`)
	if err := s.SaveSession(ctx, "acme/a#1", "f.jsonl", data, dir); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	_, got, err := s.LoadSession(ctx, "acme/a#1", dir)
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Errorf("got %q, want unchanged %q", got, data)
	}
}

func TestSlug(t *testing.T) {
	cases := []struct{ in, want string }{
		{"owner/repo#42", "owner-repo-42"},
		{"Owner/Repo", "owner-repo"},
		{"already-slug_123.foo", "already-slug_123.foo"},
		{"  spaces  ", "spaces"},
		{"a///b", "a-b"},
		{"---", ""},
		{"", ""},
		{"CAPS_AND-dots.ok", "caps_and-dots.ok"},
		{"acme/widgets#7", "acme-widgets-7"},
	}
	for _, c := range cases {
		if got := Slug(c.in); got != c.want {
			t.Errorf("Slug(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
