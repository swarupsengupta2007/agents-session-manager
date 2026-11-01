package agents

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"agents-session-manager/internal/migrate"
	"agents-session-manager/internal/model"
)

func TestAgyWireUserAndPlannerText(t *testing.T) {
	// field 19 → field 2 user_response "hello!"
	user := []byte{0x08, 0x0e, 0x20, 0x03, 0x9a, 0x01, 0x08, 0x12, 0x06, 'h', 'e', 'l', 'l', 'o', '!'}
	role, text, _ := agyTurn(agyStepUser, user, nil)
	if role != "user" || text != "hello!" {
		t.Fatalf("user turn = %s %q", role, text)
	}

	// user_response wins over query. field 1 "hidden", field 2 "shown".
	ui := []byte{0x0a, 6, 'h', 'i', 'd', 'd', 'e', 'n', 0x12, 5, 's', 'h', 'o', 'w', 'n'}
	step := append([]byte{0x08, 0x0e, 0x20, 0x03, 0x9a, 0x01, byte(len(ui))}, ui...)
	role, text, _ = agyTurn(agyStepUser, step, nil)
	if role != "user" || text != "shown" {
		t.Fatalf("prefer user_response, got %q", text)
	}

	// query is the fallback when user_response is absent.
	q := []byte{0x0a, 5, 'q', 'u', 'e', 'r', 'y'}
	step = append([]byte{0x08, 0x0e, 0x20, 0x03, 0x9a, 0x01, byte(len(q))}, q...)
	_, text, _ = agyTurn(agyStepUser, step, nil)
	if text != "query" {
		t.Fatalf("query fallback = %q", text)
	}

	// TextOrScopeItem text (field 3 → field 1) when the string fields are empty.
	item := append([]byte{0x0a, 4}, []byte("item")...)
	ui = append([]byte{0x1a, byte(len(item))}, item...)
	step = append([]byte{0x08, 0x0e, 0x20, 0x03, 0x9a, 0x01, byte(len(ui))}, ui...)
	_, text, _ = agyTurn(agyStepUser, step, nil)
	if text != "item" {
		t.Fatalf("item fallback = %q", text)
	}

	// response "ok" plus thinking "secret" — thinking is not a turn.
	pr := []byte{0x0a, 0x02, 'o', 'k', 0x1a, 0x06, 's', 'e', 'c', 'r', 'e', 't'}
	step = append([]byte{0x08, 0x0f, 0x20, 0x03, 0xa2, 0x01, byte(len(pr))}, pr...)
	role, text, _ = agyTurn(agyStepPlanner, step, nil)
	if role != "assistant" || text != "ok" {
		t.Fatalf("planner = %s %q", role, text)
	}

	// modified_response is used when response is empty. field 8 "edited".
	pr = []byte{0x42, 6, 'e', 'd', 'i', 't', 'e', 'd'}
	step = append([]byte{0x08, 0x0f, 0x20, 0x03, 0xa2, 0x01, byte(len(pr))}, pr...)
	_, text, _ = agyTurn(agyStepPlanner, step, nil)
	if text != "edited" {
		t.Fatalf("modified_response = %q", text)
	}

	// A planner step that only carries a tool call is not assistant text.
	name := []byte("grep_search")
	tool := append([]byte{0x12, byte(len(name))}, name...)
	pr = append([]byte{0x3a, byte(len(tool))}, tool...)
	step = append([]byte{0x08, 0x0f, 0x20, 0x03, 0xa2, 0x01, byte(len(pr))}, pr...)
	role, text, _ = agyTurn(agyStepPlanner, step, nil)
	if text != "" {
		t.Fatalf("tool step leaked %s %q", role, text)
	}
}

func TestAgyImportRoundTrip(t *testing.T) {
	isolateAgentHomes(t)
	home := t.TempDir()
	cwd := filepath.Join(home, "proj")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	sumPath := filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db")
	if err := os.MkdirAll(filepath.Dir(sumPath), 0o755); err != nil {
		t.Fatal(err)
	}
	sdb, err := sql.Open("sqlite", sumPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sdb.Exec(`CREATE TABLE conversation_summaries (
		conversation_id text PRIMARY KEY,
		title text NOT NULL DEFAULT "",
		preview text NOT NULL DEFAULT "",
		step_count integer NOT NULL DEFAULT 0,
		last_modified_time datetime NOT NULL,
		workspace_uris text NOT NULL,
		status text NOT NULL DEFAULT "",
		source text NOT NULL DEFAULT "",
		project_id text NOT NULL DEFAULT "",
		agent_name text NOT NULL DEFAULT "",
		parent_conversation_id text NOT NULL DEFAULT "",
		nesting_depth integer NOT NULL DEFAULT 0,
		battle_id text NOT NULL DEFAULT "",
		winning_conversation_id text NOT NULL DEFAULT "",
		not_fully_idle numeric NOT NULL DEFAULT false,
		killed numeric NOT NULL DEFAULT false,
		last_user_input_time datetime NOT NULL,
		last_user_input_step_index integer NOT NULL DEFAULT -1,
		app_data_dir text NOT NULL DEFAULT "",
		raw_summary blob,
		group_id text NOT NULL DEFAULT ""
	)`); err != nil {
		t.Fatal(err)
	}
	sdb.Close()

	when := time.Date(2026, 8, 1, 10, 0, 1, 0, time.UTC)
	replyAt := when.Add(time.Second)
	tr := &Transcript{
		Title:   "Widget",
		Cwd:     cwd,
		Created: when,
		Updated: replyAt,
		Messages: []Message{
			{Role: "user", Text: "hello from agy", Time: when},
			{Role: "assistant", Text: "world reply", Time: replyAt},
		},
	}
	a := NewAgy(home)
	id := "bbbbbbbb-1111-4222-8333-444444444444"
	plan, err := a.ImportPlan(tr, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrate.Apply(plan, filepath.Join(home, "backups")); err != nil {
		t.Fatal(err)
	}

	db, err := sql.Open("sqlite", a.convDB(id))
	if err != nil {
		t.Fatal(err)
	}
	var userVersion, trajType, source, steps int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&userVersion); err != nil {
		t.Fatal(err)
	}
	if userVersion != 1 {
		t.Fatalf("user_version %d", userVersion)
	}
	if err := db.QueryRow(`SELECT trajectory_type, source FROM trajectory_meta`).Scan(&trajType, &source); err != nil {
		t.Fatal(err)
	}
	if trajType != agyTrajCascade || source != agyTrajSourceCLI {
		t.Fatalf("trajectory meta type=%d source=%d", trajType, source)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM steps`).Scan(&steps); err != nil {
		t.Fatal(err)
	}
	if steps != 2 {
		t.Fatalf("steps %d", steps)
	}
	var blob []byte
	if err := db.QueryRow(`SELECT data FROM trajectory_metadata_blob WHERE id = 'main'`).Scan(&blob); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(blob), "file://"+cwd) {
		t.Fatal("trajectory metadata missing project uri")
	}
	var meta, payload []byte
	if err := db.QueryRow(`SELECT metadata, step_payload FROM steps WHERE idx = 0`).Scan(&meta, &payload); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(payload), "hello from agy") || !bytesContains(payload, meta) {
		t.Fatal("user step payload does not carry its metadata")
	}
	// A tool-only planner step must not become an assistant turn.
	name := []byte("grep_search")
	tool := append([]byte{0x12, byte(len(name))}, name...)
	pr := append([]byte{0x3a, byte(len(tool))}, tool...)
	toolStep := append([]byte{0x08, 0x0f, 0x20, 0x03, 0xa2, 0x01, byte(len(pr))}, pr...)
	if _, err := db.Exec(`INSERT INTO steps (idx, step_type, status, has_subtrajectory, step_payload, step_format)
		VALUES (5, 15, 3, 0, ?, 0)`, toolStep); err != nil {
		t.Fatal(err)
	}
	db.Close()

	got, err := a.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var session model.Session
	var found bool
	for _, s := range got {
		if s.ID == id {
			session = s
			found = true
		}
	}
	if !found || session.Title != "Widget" || session.Cwd != cwd || session.File == "" {
		t.Fatalf("scan found=%v %+v", found, session)
	}
	again, err := a.Extract(session)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Messages) != 2 || again.Messages[0].Role != "user" || again.Messages[0].Text != "hello from agy" || again.Messages[1].Text != "world reply" {
		t.Fatalf("messages %+v", again.Messages)
	}
	if !again.Messages[0].Time.Equal(when) || !again.Messages[1].Time.Equal(replyAt) {
		t.Fatalf("times %+v", again.Messages)
	}

	sdb, err = sql.Open("sqlite", sumPath)
	if err != nil {
		t.Fatal(err)
	}
	defer sdb.Close()
	var title, preview, status, src, uris, project string
	var stepCount, lastIdx int
	var lastUser string
	if err := sdb.QueryRow(`SELECT title, preview, step_count, status, source, workspace_uris, project_id, last_user_input_time, last_user_input_step_index
		FROM conversation_summaries WHERE conversation_id = ?`, id).Scan(
		&title, &preview, &stepCount, &status, &src, &uris, &project, &lastUser, &lastIdx); err != nil {
		t.Fatal(err)
	}
	if title != "Widget" || preview != "hello from agy" || stepCount != 2 || lastIdx != 0 {
		t.Fatalf("summary title=%q preview=%q steps=%d idx=%d", title, preview, stepCount, lastIdx)
	}
	if status != "CASCADE_RUN_STATUS_IDLE" || src != "CORTEX_TRAJECTORY_SOURCE_CLI" || project != agyDefaultProjectID {
		t.Fatalf("summary status=%q source=%q project=%q", status, src, project)
	}
	if !strings.Contains(uris, "file://"+cwd) || lastUser == "" {
		t.Fatalf("uris=%q last=%q", uris, lastUser)
	}
	proj := filepath.Join(home, ".gemini", "config", "projects", agyDefaultProjectID+".json")
	if b, err := os.ReadFile(proj); err != nil || !strings.Contains(string(b), agyDefaultProjectID) {
		t.Fatalf("project config: %v %s", err, b)
	}
}

func TestAgyImportNarrowSummary(t *testing.T) {
	isolateAgentHomes(t)
	home := t.TempDir()
	cwd := filepath.Join(home, "proj")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	id := "cccccccc-1111-4222-8333-444444444444"
	seedAgy(t, home, cwd, id, "Already here", true)
	a := NewAgy(home)
	tr := &Transcript{
		Title: "Imported", Cwd: cwd,
		Messages: []Message{{Role: "user", Text: "bring me over"}, {Role: "assistant", Text: "done"}},
	}
	newID := "dddddddd-1111-4222-8333-444444444444"
	plan, err := a.ImportPlan(tr, newID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrate.Apply(plan, filepath.Join(home, "backups")); err != nil {
		t.Fatal(err)
	}
	got, err := a.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var sawOld, sawNew bool
	for _, s := range got {
		if s.ID == id && s.Title == "Already here" {
			sawOld = true
		}
		if s.ID == newID && s.Title == "Imported" && s.Cwd == cwd {
			sawNew = true
			again, err := a.Extract(s)
			if err != nil {
				t.Fatal(err)
			}
			if len(again.Messages) != 2 || again.Messages[0].Text != "bring me over" || again.Messages[1].Text != "done" {
				t.Fatalf("messages %+v", again.Messages)
			}
		}
	}
	if !sawOld || !sawNew {
		t.Fatalf("scan old=%v new=%v %+v", sawOld, sawNew, got)
	}
}

func TestAgyImportCreatesSummaries(t *testing.T) {
	isolateAgentHomes(t)
	home := t.TempDir()
	cwd := filepath.Join(home, "proj")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	when := time.Date(2026, 8, 2, 11, 0, 0, 0, time.UTC)
	tr := &Transcript{
		Title: "Fresh", Cwd: cwd, Created: when, Updated: when,
		Messages: []Message{{Role: "user", Text: "first prompt", Time: when}},
	}
	a := NewAgy(home)
	id := "ffffffff-1111-4222-8333-444444444444"
	plan, err := a.ImportPlan(tr, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrate.Apply(plan, filepath.Join(home, "backups")); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", a.summariesPath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var userVersion int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&userVersion); err != nil {
		t.Fatal(err)
	}
	if userVersion != 3 {
		t.Fatalf("summaries user_version %d", userVersion)
	}
	var indexes int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name LIKE 'idx_conversation_summaries_%'`).Scan(&indexes); err != nil {
		t.Fatal(err)
	}
	if indexes != 2 {
		t.Fatalf("summary indexes %d", indexes)
	}
	var title, project string
	if err := db.QueryRow(`SELECT title, project_id FROM conversation_summaries WHERE conversation_id = ?`, id).Scan(&title, &project); err != nil {
		t.Fatal(err)
	}
	if title != "Fresh" || project != agyDefaultProjectID {
		t.Fatalf("summary title=%q project=%q", title, project)
	}
	got, err := a.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, s := range got {
		if s.ID == id && s.Title == "Fresh" && s.Cwd == cwd {
			found = true
			again, err := a.Extract(s)
			if err != nil {
				t.Fatal(err)
			}
			if len(again.Messages) != 1 || again.Messages[0].Text != "first prompt" {
				t.Fatalf("messages %+v", again.Messages)
			}
		}
	}
	if !found {
		t.Fatalf("scan missed fresh import: %+v", got)
	}
}

func bytesContains(haystack, needle []byte) bool {
	return len(needle) == 0 || strings.Contains(string(haystack), string(needle))
}

func TestAgyExtractJoinsReplyChunks(t *testing.T) {
	when := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	tr := &Transcript{
		Cwd:     "/tmp/proj",
		Created: when,
		Messages: []Message{
			{Role: "user", Text: "first", Time: when},
			{Role: "assistant", Text: "looking", Time: when.Add(time.Second)},
			{Role: "assistant", Text: "found it", Time: when.Add(2 * time.Second)},
			{Role: "user", Text: "second", Time: when.Add(3 * time.Second)},
			{Role: "assistant", Text: "done", Time: when.Add(4 * time.Second)},
		},
	}
	body, err := agyConversationDB("cccccccc-1111-4222-8333-444444444444", tr)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "conv.db")
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := (&Agy{}).Extract(model.Session{File: path})
	if err != nil {
		t.Fatal(err)
	}
	want := []Message{
		{Role: "user", Text: "first"},
		{Role: "assistant", Text: "looking\n\nfound it"},
		{Role: "user", Text: "second"},
		{Role: "assistant", Text: "done"},
	}
	if len(got.Messages) != len(want) {
		t.Fatalf("got %d messages: %+v", len(got.Messages), got.Messages)
	}
	for i, w := range want {
		g := got.Messages[i]
		if g.Role != w.Role || g.Text != w.Text {
			t.Fatalf("message %d = %s %q, want %s %q", i, g.Role, g.Text, w.Role, w.Text)
		}
	}
	if !got.Messages[1].Time.Equal(when.Add(time.Second)) {
		t.Fatalf("joined reply time = %v, want first chunk", got.Messages[1].Time)
	}
}

func TestAgySQLTimeMatchesAgy(t *testing.T) {
	ts := time.Date(2026, 8, 14, 6, 5, 16, 205580589, time.UTC)
	if got, want := agySQLTime(ts), "2026-08-14 06:05:16.205580589+00:00"; got != want {
		t.Fatalf("agySQLTime = %q, want %q", got, want)
	}
	if !parseAgyTime(agySQLTime(ts)).Equal(ts) {
		t.Fatal("parseAgyTime does not read agySQLTime back")
	}
}
