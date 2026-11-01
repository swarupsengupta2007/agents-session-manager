package agents

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"agents-session-manager/internal/migrate"
	"agents-session-manager/internal/model"
)

const (
	// TranscriptFormat identifies a portable session file written by this tool.
	TranscriptFormat = "agents-session-manager/transcript"
	// TranscriptVersion is the only file version this build reads and writes.
	TranscriptVersion = 1
	// TranscriptFileSuffix is appended to the suggested export file name.
	TranscriptFileSuffix = ".session.json"
)

// fileDoc is the on-disk transcript. It keeps the turns and enough provenance
// to import into any harness, and it leaves out local artifact paths.
type fileDoc struct {
	Format   string     `json:"format"`
	Version  int        `json:"version"`
	Source   fileSource `json:"source"`
	Title    string     `json:"title"`
	Cwd      string     `json:"cwd"`
	Model    string     `json:"model,omitempty"`
	Created  time.Time  `json:"created"`
	Updated  time.Time  `json:"updated"`
	Messages []fileMsg  `json:"messages"`
}

type fileSource struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	Cwd   string `json:"cwd,omitempty"`
}

type fileMsg struct {
	Role  string     `json:"role"`
	Text  string     `json:"text"`
	Time  time.Time  `json:"time,omitempty"`
	Model string     `json:"model,omitempty"`
	Tools []ToolCall `json:"tools,omitempty"`
}

// SessionFileName builds a portable file name from a title, then an id.
func SessionFileName(title, id string) string {
	base := sanitizeFileComponent(title)
	if base == "" {
		base = sanitizeFileComponent(id)
	}
	if base == "" {
		return "session.json"
	}
	return base + TranscriptFileSuffix
}

func sanitizeFileComponent(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		switch {
		case r < 32 || strings.ContainsRune(`<>:"/\|?*`, r):
			if !prevDash && b.Len() > 0 {
				b.WriteByte('-')
				prevDash = true
			}
		case unicode.IsSpace(r):
			if !prevDash && b.Len() > 0 {
				b.WriteByte('-')
				prevDash = true
			}
		default:
			b.WriteRune(r)
			prevDash = false
		}
	}
	out := strings.Trim(b.String(), " .-")
	if len(out) > 80 {
		out = strings.TrimRight(out[:80], " .-")
	}
	if out == "." || out == ".." {
		return ""
	}
	return out
}

// ExportDestination turns a picker or CLI path into a transcript file path.
// An existing directory receives fileName inside it. Anything else is the file.
func ExportDestination(chosen, fileName string) (string, error) {
	chosen = filepath.Clean(strings.TrimSpace(chosen))
	if chosen == "" || chosen == "." {
		return "", fmt.Errorf("choose a directory or a file path")
	}
	st, err := os.Stat(chosen)
	if err == nil && st.IsDir() {
		if strings.TrimSpace(fileName) == "" {
			fileName = "session.json"
		}
		return filepath.Join(chosen, fileName), nil
	}
	if err == nil && !st.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a file", chosen)
	}
	if filepath.Dir(chosen) == chosen {
		return "", fmt.Errorf("refuse to write a transcript at %s", chosen)
	}
	return chosen, nil
}

// ExpandUserPath expands a leading ~/ and returns a cleaned absolute path.
// ~user is refused. A relative path is resolved against the process directory.
func ExpandUserPath(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("empty path")
	}
	if strings.HasPrefix(raw, "~") {
		rest := raw[1:]
		if rest != "" && rest[0] != '/' && rest[0] != filepath.Separator {
			return "", fmt.Errorf("~user paths are not supported: %s", raw)
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("expand ~: %w", err)
		}
		raw = home + rest
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", err
	}
	return filepath.Clean(abs), nil
}

func transcriptFromSession(t *Transcript) fileDoc {
	doc := fileDoc{
		Format:  TranscriptFormat,
		Version: TranscriptVersion,
		Source: fileSource{
			Kind:  string(t.Source.Kind),
			ID:    t.Source.ID,
			Title: t.Source.Title,
			Cwd:   t.Source.Cwd,
		},
		Title:   t.Title,
		Cwd:     t.Cwd,
		Model:   t.Model,
		Created: t.Created.UTC(),
		Updated: t.Updated.UTC(),
	}
	for _, m := range t.Messages {
		msg := fileMsg{Role: m.Role, Text: m.Text, Model: m.Model, Tools: m.Tools}
		if !m.Time.IsZero() {
			msg.Time = m.Time.UTC()
		}
		doc.Messages = append(doc.Messages, msg)
	}
	return doc
}

func (d fileDoc) toTranscript() (*Transcript, error) {
	if d.Format != TranscriptFormat {
		return nil, fmt.Errorf("transcript file format %q is not %s", d.Format, TranscriptFormat)
	}
	if d.Version != TranscriptVersion {
		return nil, fmt.Errorf("transcript file version %d is not supported", d.Version)
	}
	t := &Transcript{
		Source: model.Session{
			Kind:  model.Kind(d.Source.Kind),
			ID:    d.Source.ID,
			Title: d.Source.Title,
			Cwd:   d.Source.Cwd,
		},
		Title:   d.Title,
		Cwd:     d.Cwd,
		Model:   d.Model,
		Created: d.Created,
		Updated: d.Updated,
	}
	for _, m := range d.Messages {
		if m.Role == "assistant" && len(m.Tools) > 0 {
			t.addJoined(m.Role, m.Text, m.Model, m.Time)
			for _, tc := range m.Tools {
				t.addTool(tc, m.Model, m.Time)
			}
			continue
		}
		t.add(m.Role, m.Text, m.Model, m.Time)
	}
	t.ensureMeta()
	if len(t.Messages) == 0 {
		return nil, fmt.Errorf("transcript file has no messages")
	}
	return t, nil
}

func marshalTranscript(t *Transcript) ([]byte, error) {
	t.ensureMeta()
	body, err := json.MarshalIndent(transcriptFromSession(t), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(body, '\n'), nil
}

// ReadTranscriptFile loads a portable transcript written by ExportFilePlan.
func ReadTranscriptFile(path string) (*Transcript, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc fileDoc
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("transcript file: %w", err)
	}
	return doc.toTranscript()
}

// ExportFilePlan extracts s and plans a write of the portable transcript to path.
// path must be the file, not a directory. An existing file is overwritten and
// the previous bytes are backed up when the plan is applied.
func ExportFilePlan(src Agent, s model.Session, path string) (*migrate.Plan, error) {
	path = filepath.Clean(strings.TrimSpace(path))
	if path == "" || path == "." || filepath.Dir(path) == path {
		return nil, fmt.Errorf("refuse to write a transcript at %s", path)
	}
	st, statErr := os.Stat(path)
	if statErr == nil && st.IsDir() {
		return nil, fmt.Errorf("%s is a directory", path)
	}
	if statErr == nil && !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if statErr != nil && !os.IsNotExist(statErr) {
		return nil, statErr
	}
	t, err := ExtractTranscript(src, s)
	if err != nil {
		return nil, err
	}
	body, err := marshalTranscript(t)
	if err != nil {
		return nil, err
	}
	verb := "write"
	if statErr == nil {
		verb = "overwrite"
	}
	plan := &migrate.Plan{
		Agent:     string(src.Kind()),
		Transfer:  TransferExportFile,
		FromKind:  string(src.Kind()),
		ToKind:    "file",
		NewTitle:  t.Title,
		LockKinds: []string{string(src.Kind())},
	}
	plan.Add(migrate.Action{
		Kind: migrate.WriteFile,
		Src:  path,
		New:  string(body),
		Desc: fmt.Sprintf("%s transcript %s (%d messages)", verb, path, len(t.Messages)),
	})
	return plan, nil
}

// ImportFilePlan reads a portable transcript and plans a native copy in dst.
// The file does not need the source harness or the source machine.
// cwd is the project directory on this machine. When it is empty, the path
// recorded in the file is used only if that directory exists here. A path
// from another computer must be replaced with --cwd or the directory picker.
// The copy gets a new session id. The file is not modified.
func ImportFilePlan(dst Agent, path, cwd string) (*migrate.Plan, error) {
	t, err := ReadTranscriptFile(path)
	if err != nil {
		return nil, err
	}
	local, err := resolveImportCwd(t.Cwd, cwd)
	if err != nil {
		return nil, err
	}
	t.Cwd = local
	newID := newSessionID()
	plan, err := importPlan(dst, t, newID)
	if err != nil {
		return nil, err
	}
	from := string(t.Source.Kind)
	if from == "" {
		from = "file"
	}
	plan.Transfer = TransferImportFile
	plan.FromKind = from
	plan.ToKind = string(dst.Kind())
	plan.NewID = newID
	plan.NewTitle = t.Title
	plan.OldCwd = t.Cwd
	plan.LockKinds = []string{string(dst.Kind())}
	if plan.Empty() {
		return nil, fmt.Errorf("no actions planned")
	}
	return plan, nil
}

// resolveImportCwd picks the project directory to record in the target harness.
// override is a path the user chose on this machine. The path stored in the
// file is accepted only when it is already an absolute directory here.
func resolveImportCwd(stored, override string) (string, error) {
	if strings.TrimSpace(override) != "" {
		abs, err := ExpandUserPath(override)
		if err != nil {
			return "", err
		}
		if err := requireProjectDir(abs); err != nil {
			return "", fmt.Errorf("project path: %w", err)
		}
		return abs, nil
	}
	stored = strings.TrimSpace(stored)
	if stored == "" {
		return "", fmt.Errorf("transcript has no project path; pass --cwd, a directory on this machine")
	}
	if !filepath.IsAbs(stored) {
		return "", fmt.Errorf("project path %q is not on this machine; pass --cwd", stored)
	}
	if err := requireProjectDir(stored); err != nil {
		return "", fmt.Errorf("project path %q is not on this machine; pass --cwd", stored)
	}
	return filepath.Clean(stored), nil
}

func requireProjectDir(path string) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("%s is not a directory", path)
	}
	return nil
}
