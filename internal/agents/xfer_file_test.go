package agents

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agents-session-manager/internal/migrate"
	"agents-session-manager/internal/model"
)

func isolateAgentHomes(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"CLAUDE_CONFIG_DIR", "CODEX_HOME", "GROK_HOME", "GEMINI_HOME",
		"QWEN_HOME", "MUSE_HOME", "MUSE_CONFIG", "XDG_DATA_HOME", "XDG_CONFIG_HOME",
	} {
		t.Setenv(k, "")
	}
}

func seedClaudeText(t *testing.T, home, cwd, id string) string {
	t.Helper()
	dir := filepath.Join(home, ".claude", "projects", EncodePath(cwd))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := strings.Join([]string{
		`{"type":"user","cwd":"` + cwd + `","timestamp":"2026-08-01T10:00:01Z","message":{"role":"user","content":"hello from file"}}`,
		`{"type":"assistant","cwd":"` + cwd + `","timestamp":"2026-08-01T10:00:02Z","message":{"role":"assistant","model":"claude-test","content":[{"type":"text","text":"world reply"}]}}`,
		`{"type":"ai-title","aiTitle":"File round trip","sessionId":"` + id + `"}`,
	}, "\n") + "\n"
	p := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestExportFileRoundTripAnyHarness(t *testing.T) {
	isolateAgentHomes(t)
	home := t.TempDir()
	cwd := filepath.Join(home, "proj")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	id := "aaaaaaaa-1111-2222-3333-444444444444"
	native := seedClaudeText(t, home, cwd, id)
	src := NewClaudeAt(filepath.Join(home, ".claude"))
	ss, err := src.Scan(context.Background())
	if err != nil || len(ss) != 1 {
		t.Fatalf("scan: %v %+v", err, ss)
	}

	dir := filepath.Join(home, "exports")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	dest, err := ExportDestination(dir, SessionFileName(ss[0].Title, ss[0].ID))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(dest, "File-round-trip.session.json") {
		t.Fatalf("dest = %s", dest)
	}
	plan, err := ExportFilePlan(src, ss[0], dest)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Transfer != TransferExportFile || plan.FromKind != string(model.Claude) || plan.ToKind != "file" {
		t.Fatalf("plan meta: %+v", plan)
	}
	if _, err := migrate.Apply(plan, filepath.Join(home, "backups")); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), native) {
		t.Fatalf("portable file leaked the native path:\n%s", body)
	}
	tr, err := ReadTranscriptFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if tr.Title != "File round trip" || tr.Cwd != cwd || tr.Source.ID != id || tr.Source.Kind != model.Claude {
		t.Fatalf("transcript: %+v", tr)
	}
	if len(tr.Messages) != 2 || tr.Messages[0].Text != "hello from file" || tr.Messages[1].Text != "world reply" {
		t.Fatalf("messages: %+v", tr.Messages)
	}

	// Source session is untouched.
	ss, _ = src.Scan(context.Background())
	if len(ss) != 1 || ss[0].ID != id {
		t.Fatalf("source changed: %+v", ss)
	}

	other := filepath.Join(home, "elsewhere")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	dsts := []Agent{
		NewClaudeAt(filepath.Join(home, ".claude")),
		NewCodex(home),
		NewGrok(home),
		NewQwen(home),
		NewAgy(home),
		NewMuse(home),
	}
	for _, dst := range dsts {
		imp, err := ImportFilePlan(dst, dest, other)
		if err != nil {
			t.Fatalf("%s import plan: %v", dst.Kind(), err)
		}
		if imp.Transfer != TransferImportFile || imp.ToKind != string(dst.Kind()) || imp.NewID == "" || imp.NewID == id {
			t.Fatalf("%s plan meta: %+v", dst.Kind(), imp)
		}
		if imp.OldCwd != other {
			t.Fatalf("%s cwd = %s", dst.Kind(), imp.OldCwd)
		}
		if _, err := migrate.Apply(imp, filepath.Join(home, "backups")); err != nil {
			t.Fatalf("%s apply: %v", dst.Kind(), err)
		}
		got, err := dst.Scan(context.Background())
		if err != nil {
			t.Fatalf("%s scan: %v", dst.Kind(), err)
		}
		var found *model.Session
		for i := range got {
			if got[i].ID == imp.NewID {
				found = &got[i]
				break
			}
		}
		if found == nil {
			t.Fatalf("%s did not list %s: %+v", dst.Kind(), imp.NewID, got)
		}
		if found.Cwd != other {
			t.Fatalf("%s session: %+v", dst.Kind(), *found)
		}
		// Muse names a log from its first prompt when session-index.db is absent.
		if dst.Kind() == model.Muse {
			if found.Title != "File round trip" && found.Title != "hello from file" {
				t.Fatalf("muse session: %+v", *found)
			}
		} else if found.Title != "File round trip" {
			t.Fatalf("%s session: %+v", dst.Kind(), *found)
		}
		again, err := ExtractTranscript(dst, *found)
		if err != nil {
			t.Fatalf("%s re-extract: %v", dst.Kind(), err)
		}
		if !textsContain(again, "hello from file") || !textsContain(again, "world reply") {
			t.Fatalf("%s lost message text: %+v", dst.Kind(), again.Messages)
		}
	}
}

func textsContain(t *Transcript, needle string) bool {
	for _, m := range t.Messages {
		if strings.Contains(m.Text, needle) {
			return true
		}
	}
	return false
}

func TestExportFileOverwriteAndReject(t *testing.T) {
	isolateAgentHomes(t)
	home := t.TempDir()
	cwd := filepath.Join(home, "proj")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	id := "aaaaaaaa-1111-2222-3333-444444444444"
	seedClaudeText(t, home, cwd, id)
	src := NewClaudeAt(filepath.Join(home, ".claude"))
	ss, err := src.Scan(context.Background())
	if err != nil || len(ss) != 1 {
		t.Fatalf("scan: %v %+v", err, ss)
	}
	dest := filepath.Join(home, "out.session.json")
	if err := os.WriteFile(dest, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan, err := ExportFilePlan(src, ss[0], dest)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.Actions[0].Desc, "overwrite") {
		t.Fatalf("desc = %s", plan.Actions[0].Desc)
	}
	if _, err := migrate.Apply(plan, filepath.Join(home, "backups")); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTranscriptFile(dest); err != nil {
		t.Fatal(err)
	}

	if _, err := ExportFilePlan(src, ss[0], home); err == nil {
		t.Fatal("expected directory refusal")
	}
	bad := filepath.Join(home, "bad.json")
	if err := os.WriteFile(bad, []byte(`{"format":"nope","version":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTranscriptFile(bad); err == nil || !strings.Contains(err.Error(), "format") {
		t.Fatalf("bad format: %v", err)
	}
	if err := os.WriteFile(bad, []byte(`{"format":"agents-session-manager/transcript","version":99}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTranscriptFile(bad); err == nil || !strings.Contains(err.Error(), "version") {
		t.Fatalf("bad version: %v", err)
	}
	emptyCwd := filepath.Join(home, "nocwd.session.json")
	if err := os.WriteFile(emptyCwd, []byte(`{"format":"agents-session-manager/transcript","version":1,"source":{"kind":"claude","id":"x"},"messages":[{"role":"user","text":"hi"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ImportFilePlan(src, emptyCwd, ""); err == nil || !strings.Contains(err.Error(), "project path") {
		t.Fatalf("empty cwd: %v", err)
	}
}

func TestImportFileFromAnotherMachine(t *testing.T) {
	isolateAgentHomes(t)
	home := t.TempDir()
	local := filepath.Join(home, "local-proj")
	if err := os.MkdirAll(local, 0o755); err != nil {
		t.Fatal(err)
	}
	// A transcript copied from a computer this process cannot see.
	// Nothing from that machine — no source harness, no project directory —
	// is on disk. The original path must not be written into the target.
	foreign := `/Users/other/code/widget`
	body := `{
  "format": "agents-session-manager/transcript",
  "version": 1,
  "source": {"kind": "claude", "id": "src-from-elsewhere", "cwd": "` + foreign + `"},
  "title": "From another machine",
  "cwd": "` + foreign + `",
  "model": "claude-test",
  "messages": [
    {"role": "user", "text": "hello from elsewhere"},
    {"role": "assistant", "text": "world reply", "model": "claude-test"}
  ]
}
`
	file := filepath.Join(home, "elsewhere.session.json")
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := NewQwen(home)
	if _, err := ImportFilePlan(dst, file, ""); err == nil || !strings.Contains(err.Error(), "not on this machine") {
		t.Fatalf("missing foreign path: %v", err)
	}
	if _, err := ImportFilePlan(dst, file, filepath.Join(home, "missing")); err == nil {
		t.Fatal("expected a missing --cwd to be refused")
	}
	plan, err := ImportFilePlan(dst, file, local)
	if err != nil {
		t.Fatal(err)
	}
	if plan.OldCwd != local || plan.ToKind != string(model.Qwen) || plan.FromKind != string(model.Claude) {
		t.Fatalf("plan: %+v", plan)
	}
	if strings.Contains(plan.Actions[0].New, foreign) {
		t.Fatal("native transcript kept the other machine's project path")
	}
	if _, err := migrate.Apply(plan, filepath.Join(home, "backups")); err != nil {
		t.Fatal(err)
	}
	got, err := dst.Scan(context.Background())
	if err != nil || len(got) != 1 {
		t.Fatalf("scan: %v %+v", err, got)
	}
	if got[0].Cwd != local || got[0].Title != "From another machine" || got[0].ID == "src-from-elsewhere" {
		t.Fatalf("session: %+v", got[0])
	}
	again, err := ExtractTranscript(dst, got[0])
	if err != nil {
		t.Fatal(err)
	}
	if !textsContain(again, "hello from elsewhere") || !textsContain(again, "world reply") {
		t.Fatalf("messages: %+v", again.Messages)
	}
	// The portable file still names the original machine.
	tr, err := ReadTranscriptFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if tr.Cwd != foreign || tr.Source.Kind != model.Claude {
		t.Fatalf("file was rewritten: %+v", tr)
	}
}

func TestSessionFileName(t *testing.T) {
	if got := SessionFileName("Fix the widget", "id"); got != "Fix-the-widget.session.json" {
		t.Fatalf("got %s", got)
	}
	if got := SessionFileName("a/b:c", "id"); got != "a-b-c.session.json" {
		t.Fatalf("got %s", got)
	}
	if got := SessionFileName("", "abc"); got != "abc.session.json" {
		t.Fatalf("got %s", got)
	}
	if got := SessionFileName("", ""); got != "session.json" {
		t.Fatalf("got %s", got)
	}
}
