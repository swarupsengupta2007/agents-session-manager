package agents

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"agents-session-manager/internal/migrate"
	"agents-session-manager/internal/model"
)

func TestExportClaudeToQwen(t *testing.T) {
	home := t.TempDir()
	cwd := filepath.Join(home, "proj")
	os.MkdirAll(cwd, 0o755)
	id := "aaaaaaaa-1111-2222-3333-444444444444"
	seedClaude(t, home, cwd, id)

	src := NewClaude(home)
	dst := NewQwen(home)
	ss, err := src.Scan(context.Background())
	if err != nil || len(ss) != 1 {
		t.Fatalf("scan: %v %+v", err, ss)
	}
	plan, err := TransferPlan(src, dst, ss[0], TransferExport)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Transfer != TransferExport || plan.NewID == "" || plan.NewID == id {
		t.Fatalf("plan meta: %+v", plan)
	}
	if _, err := migrate.Apply(plan, filepath.Join(home, "backups")); err != nil {
		t.Fatal(err)
	}

	// Source still listed.
	ss, _ = src.Scan(context.Background())
	if len(ss) != 1 || ss[0].ID != id {
		t.Fatalf("source should remain: %+v", ss)
	}
	got, err := dst.Scan(context.Background())
	if err != nil || len(got) != 1 {
		t.Fatalf("dest scan: %v %+v", err, got)
	}
	if got[0].ID == id {
		t.Fatal("dest reused source id")
	}
	if got[0].Title != "Fix the widget" {
		t.Fatalf("dest title = %q", got[0].Title)
	}
	if got[0].Cwd != cwd {
		t.Fatalf("dest cwd = %q", got[0].Cwd)
	}
}

func TestMigrateClaudeToCodexArchivesSource(t *testing.T) {
	home := t.TempDir()
	cwd := filepath.Join(home, "proj")
	os.MkdirAll(cwd, 0o755)
	id := "aaaaaaaa-1111-2222-3333-444444444444"
	seedClaude(t, home, cwd, id)

	src := NewClaude(home)
	dst := NewCodex(home)
	ss, _ := src.Scan(context.Background())
	plan, err := TransferPlan(src, dst, ss[0], TransferMigrate)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrate.Apply(plan, filepath.Join(home, "backups")); err != nil {
		t.Fatal(err)
	}
	ss, _ = src.Scan(context.Background())
	if len(ss) != 0 {
		t.Fatalf("source should be archived: %+v", ss)
	}
	got, err := dst.Scan(context.Background())
	if err != nil || len(got) != 1 || got[0].Title != "Fix the widget" {
		t.Fatalf("dest: %v %+v", err, got)
	}
}

func TestMigrateSameStoreRefused(t *testing.T) {
	home := t.TempDir()
	cwd := filepath.Join(home, "proj")
	os.MkdirAll(cwd, 0o755)
	seedClaude(t, home, cwd, "aaaaaaaa-1111-2222-3333-444444444444")
	a := NewClaude(home)
	ss, _ := a.Scan(context.Background())
	if _, err := TransferPlan(a, a, ss[0], TransferMigrate); err == nil {
		t.Fatal("expected refuse")
	}
	plan, err := TransferPlan(a, a, ss[0], TransferExport)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrate.Apply(plan, filepath.Join(home, "backups")); err != nil {
		t.Fatal(err)
	}
	ss, _ = a.Scan(context.Background())
	if len(ss) != 2 {
		t.Fatalf("export to self should duplicate, got %d", len(ss))
	}
}

func TestExportQwenToGrokRoundTrip(t *testing.T) {
	home := t.TempDir()
	cwd := filepath.Join(home, "proj")
	os.MkdirAll(cwd, 0o755)
	id := "6d5dd3d9-01b8-4df0-a6a5-47391860d6f3"
	seedQwen(t, home, cwd, id, "hi from qwen")
	src := NewQwen(home)
	dst := NewGrok(home)
	ss, _ := src.Scan(context.Background())
	plan, err := TransferPlan(src, dst, ss[0], TransferExport)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrate.Apply(plan, filepath.Join(home, "backups")); err != nil {
		t.Fatal(err)
	}
	got, err := dst.Scan(context.Background())
	if err != nil || len(got) != 1 {
		t.Fatalf("grok scan: %v %+v", err, got)
	}
	if got[0].Title != "hi from qwen" || got[0].Kind != model.Grok {
		t.Fatalf("grok session: %+v", got[0])
	}
	tr, err := ExtractTranscript(dst, got[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.Messages) < 1 {
		t.Fatalf("re-extract empty: %+v", tr)
	}
}

func TestClaudeExtractKeepsToolCalls(t *testing.T) {
	home := t.TempDir()
	cwd := filepath.Join(home, "proj")
	dir := filepath.Join(home, ".claude", "projects", EncodePath(cwd))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"type":"user","timestamp":"2026-08-01T10:00:01Z","message":{"role":"user","content":"list the files"}}`,
		`{"type":"assistant","timestamp":"2026-08-01T10:00:02Z","message":{"role":"assistant","model":"claude-test","content":[{"type":"thinking","thinking":"secret plan"}]}}`,
		`{"type":"assistant","timestamp":"2026-08-01T10:00:03Z","message":{"role":"assistant","model":"claude-test","content":[{"type":"text","text":"Checking now."}]}}`,
		`{"type":"assistant","timestamp":"2026-08-01T10:00:04Z","message":{"role":"assistant","model":"claude-test","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls && echo <ok>"}}]}}`,
		`{"type":"user","timestamp":"2026-08-01T10:00:05Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"a.go\nb.go<system-reminder>harness note</system-reminder>"}]},"toolUseResult":{"stdout":"a.go\nb.go"}}`,
		`{"type":"assistant","timestamp":"2026-08-01T10:00:05Z","message":{"role":"assistant","model":"claude-test","content":[{"type":"tool_use","id":"t2","name":"Read","input":{"file_path":"/x"}}]}}`,
		`{"type":"user","timestamp":"2026-08-01T10:00:06Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t2","is_error":true,"content":[{"type":"text","text":"File does not exist."}]}]}}`,
		`{"type":"user","timestamp":"2026-08-01T10:00:06Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"unknown","content":"orphan result"}]}}`,
		`{"type":"assistant","timestamp":"2026-08-01T10:00:06Z","isApiErrorMessage":true,"error":"authentication_failed","message":{"role":"assistant","model":"<synthetic>","content":[{"type":"text","text":"Login expired · Please run /login"}]}}`,
		`{"type":"assistant","timestamp":"2026-08-01T10:00:06Z","isSidechain":true,"message":{"role":"assistant","model":"claude-test","content":[{"type":"text","text":"subagent notes"}]}}`,
		`{"type":"assistant","timestamp":"2026-08-01T10:00:07Z","message":{"role":"assistant","model":"claude-test","content":[{"type":"text","text":"Two files: a.go and b.go."}]}}`,
		`{"type":"user","timestamp":"2026-08-01T10:00:08Z","message":{"role":"user","content":[{"type":"text","text":"thanks"},{"type":"image","source":{"type":"base64","data":"AAAA"}}]}}`,
	}
	path := filepath.Join(dir, "cccccccc-1111-2222-3333-444444444444.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tr, err := NewClaude(home).Extract(model.Session{File: path})
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.Messages) != 4 {
		t.Fatalf("got %d messages: %+v", len(tr.Messages), tr.Messages)
	}
	m := tr.Messages[1]
	if m.Role != "assistant" || m.Text != "Checking now." || m.Model != "claude-test" {
		t.Fatalf("assistant before tools = %+v", m)
	}
	wantTools := []ToolCall{
		{ID: "t1", Name: "Bash", Input: `{"command":"ls && echo <ok>"}`, Output: "a.go\nb.go"},
		{ID: "t2", Name: "Read", Input: `{"file_path":"/x"}`, Output: "File does not exist.", IsError: true},
	}
	if len(m.Tools) != len(wantTools) {
		t.Fatalf("tools = %+v", m.Tools)
	}
	for i, w := range wantTools {
		if m.Tools[i] != w {
			t.Fatalf("tool %d = %+v, want %+v", i, m.Tools[i], w)
		}
	}
	if g := tr.Messages[2]; g.Role != "assistant" || g.Text != "Two files: a.go and b.go." || len(g.Tools) != 0 {
		t.Fatalf("assistant after tools = %+v", g)
	}
	if g := tr.Messages[3]; g.Role != "user" || g.Text != "thanks" {
		t.Fatalf("last user = %+v", g)
	}

	imp := tr.forImport()
	want := []Message{
		{Role: "user", Text: "list the files"},
		{Role: "assistant", Text: "Checking now.\n\n" +
			"[Tool call: Bash]\n{\"command\":\"ls && echo <ok>\"}\n[Tool result]\na.go\nb.go\n\n" +
			"[Tool call: Read]\n{\"file_path\":\"/x\"}\n[Tool result: error]\nFile does not exist.\n\n" +
			"Two files: a.go and b.go."},
		{Role: "user", Text: "thanks"},
	}
	if len(imp.Messages) != len(want) {
		t.Fatalf("import messages = %+v", imp.Messages)
	}
	for i, w := range want {
		if g := imp.Messages[i]; g.Role != w.Role || g.Text != w.Text || len(g.Tools) != 0 {
			t.Fatalf("import %d = %s %q, want %s %q", i, g.Role, g.Text, w.Role, w.Text)
		}
	}
	if len(tr.Messages[1].Tools) != 2 {
		t.Fatal("forImport changed the source transcript")
	}
}

func TestCodexExtractKeepsToolCalls(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	lines := []string{
		`{"timestamp":"2026-08-01T10:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"check mounts"}]}}`,
		`{"timestamp":"2026-08-01T10:00:02Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"findmnt\"}","call_id":"c1"}}`,
		`{"timestamp":"2026-08-01T10:00:03Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"/mnt/a xfs"}}`,
		`{"timestamp":"2026-08-01T10:00:04Z","type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","input":"*** Begin Patch","call_id":"c2"}}`,
		`{"timestamp":"2026-08-01T10:00:05Z","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c2","output":"Success."}}`,
		`{"timestamp":"2026-08-01T10:00:06Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Mounted."}]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tr, err := (&Codex{}).Extract(model.Session{File: path})
	if err != nil {
		t.Fatal(err)
	}
	if len(tr.Messages) != 3 {
		t.Fatalf("got %+v", tr.Messages)
	}
	tools := tr.Messages[1].Tools
	if len(tools) != 2 || tools[0].Name != "exec_command" || tools[0].Input != `{"cmd":"findmnt"}` ||
		tools[0].Output != "/mnt/a xfs" || tools[1].Name != "apply_patch" || tools[1].Output != "Success." {
		t.Fatalf("tools = %+v", tools)
	}
	if tr.Messages[2].Text != "Mounted." {
		t.Fatalf("reply = %+v", tr.Messages[2])
	}
}

func TestTranscriptFileKeepsTools(t *testing.T) {
	tr := &Transcript{Title: "T", Cwd: "/tmp/p", Messages: []Message{
		{Role: "user", Text: "go", Time: time.Unix(1, 0).UTC()},
	}}
	tr.addJoined("assistant", "Looking.", "m", time.Unix(2, 0).UTC())
	tr.addTool(ToolCall{ID: "x", Name: "Bash", Input: "ls"}, "m", time.Unix(3, 0).UTC())
	tr.setToolResult("x", strings.Repeat("é", toolOutputStoreCap), false)
	body, err := marshalTranscript(tr)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"tools": [`) {
		t.Fatalf("file has no tools:\n%s", body)
	}
	var doc fileDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	back, err := doc.toTranscript()
	if err != nil {
		t.Fatal(err)
	}
	got := back.Messages[1].Tools
	if len(got) != 1 || got[0].Name != "Bash" || got[0].Input != "ls" {
		t.Fatalf("tools after round trip = %+v", got)
	}
	if out := got[0].Output; len(out) > toolOutputStoreCap+64 || !utf8.ValidString(out) || !strings.Contains(out, "more bytes truncated") {
		t.Fatalf("output not capped cleanly: %d bytes", len(out))
	}
}
