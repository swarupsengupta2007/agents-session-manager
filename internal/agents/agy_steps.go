package agents

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"agents-session-manager/internal/model"

	_ "modernc.org/sqlite"
)

// Agy stores each conversation as SQLite. The step_payload column is a
// gemini_coder.Step protobuf (package exa.cortex_pb messages inside it):
//
//	field 1  step type (14 user input, 15 planner response)
//	field 4  status (3 = done)
//	field 5  CortexStepMetadata
//	field 19 CortexStepUserInput
//	field 20 CortexStepPlannerResponse
//
// User text is user_response (field 2), then query (field 1), then the
// text arm of TextOrScopeItem (field 3 → field 1). Assistant text is
// response (field 1), then modified_response (field 8). Thinking and
// tool-only planner steps are not transcript turns.

const (
	agyStepUser         = 14
	agyStepPlanner      = 15
	agyStatusDone       = 3
	agySourceUser       = 4 // CORTEX_STEP_SOURCE_USER_EXPLICIT
	agySourceModel      = 2 // CORTEX_STEP_SOURCE_MODEL
	agyTrajCascade      = 4 // CORTEX_TRAJECTORY_TYPE_CASCADE
	agyTrajSourceCLI    = 17
	agyDefaultProjectID = "default-cli-project"
)

func (a *Agy) Extract(s model.Session) (*Transcript, error) {
	t := &Transcript{Title: s.Title, Cwd: s.Cwd, Model: s.Model, Created: s.CreatedAt, Updated: s.UpdatedAt}
	if s.File == "" {
		return t, nil
	}
	msgs, err := agyReadMessages(s.File)
	if err != nil {
		return t, err
	}
	for _, m := range msgs {
		// agy splits one reply across several planner steps (text before
		// each tool call).
		t.addJoined(m.Role, m.Text, m.Model, m.Time)
	}
	return t, nil
}

func agyReadMessages(path string) ([]Message, error) {
	db, err := sql.Open("sqlite", sqliteRO(path))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT step_type, step_payload, metadata FROM steps ORDER BY idx`)
	if err != nil {
		// Older imports created a stub table with only idx.
		if strings.Contains(err.Error(), "no such column") || strings.Contains(err.Error(), "no such table") {
			return nil, nil
		}
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var stepType int
		var payload, meta []byte
		if err := rows.Scan(&stepType, &payload, &meta); err != nil {
			return nil, err
		}
		role, text, ts := agyTurn(stepType, payload, meta)
		if role == "" || strings.TrimSpace(text) == "" {
			continue
		}
		out = append(out, Message{Role: role, Text: text, Time: ts})
	}
	return out, rows.Err()
}

func agyTurn(stepType int, payload, meta []byte) (role, text string, ts time.Time) {
	ts = agyMetaTime(meta)
	fs, ok := pbParse(payload)
	if !ok {
		return "", "", ts
	}
	if ts.IsZero() {
		if sub, ok := pbSub(fs, 5); ok {
			ts = agyTimeFromMeta(sub)
		}
	}
	if stepType == 0 {
		if v, ok := pbVar(fs, 1); ok {
			stepType = int(v)
		}
	}
	switch stepType {
	case agyStepUser:
		fields := fs
		if sub, ok := pbSub(fs, 19); ok {
			fields = sub
		}
		return "user", agyUserFields(fields), ts
	case agyStepPlanner:
		fields := fs
		if sub, ok := pbSub(fs, 20); ok {
			fields = sub
		}
		return "assistant", agyPlannerFields(fields), ts
	default:
		return "", "", ts
	}
}

func agyUserFields(fs []pbField) string {
	if s := pbString(fs, 2); s != "" {
		return s
	}
	if s := pbString(fs, 1); s != "" {
		return s
	}
	var b strings.Builder
	for _, item := range pbSubs(fs, 3) {
		s := pbString(item, 1)
		if s == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(s)
	}
	return b.String()
}

func agyPlannerFields(fs []pbField) string {
	if s := pbString(fs, 1); s != "" {
		return s
	}
	return pbString(fs, 8)
}

func agyMetaTime(meta []byte) time.Time {
	fs, ok := pbParse(meta)
	if !ok {
		return time.Time{}
	}
	return agyTimeFromMeta(fs)
}

func agyTimeFromMeta(fs []pbField) time.Time {
	ts, ok := pbSub(fs, 1)
	if !ok {
		return time.Time{}
	}
	sec, ok := pbVar(ts, 1)
	if !ok {
		return time.Time{}
	}
	nsec, _ := pbVar(ts, 2)
	if nsec > 999999999 {
		nsec = 0
	}
	return time.Unix(int64(sec), int64(nsec)).UTC()
}

func agyConversationDB(convID string, t *Transcript) ([]byte, error) {
	dir, err := os.MkdirTemp("", "asm-agy-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "conv.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	if err := agyCreateSchema(db); err != nil {
		db.Close()
		return nil, err
	}
	trajID := newSessionID()
	if _, err := db.Exec(`INSERT INTO trajectory_meta (trajectory_id, cascade_id, trajectory_type, source)
		VALUES (?, ?, ?, ?)`, trajID, convID, agyTrajCascade, agyTrajSourceCLI); err != nil {
		db.Close()
		return nil, err
	}
	blob := agyTrajectoryBlob(convID, t.Cwd, t.Created)
	if _, err := db.Exec(`INSERT INTO trajectory_metadata_blob (id, data) VALUES ('main', ?)`, blob); err != nil {
		db.Close()
		return nil, err
	}
	idx := 0
	for i, m := range t.Messages {
		if strings.TrimSpace(m.Text) == "" {
			continue
		}
		ts := msgTime(t, i)
		stepType := agyStepUser
		source := uint64(agySourceUser)
		if m.Role == "assistant" {
			stepType = agyStepPlanner
			source = agySourceModel
		}
		meta := agyStepMeta(ts, source)
		var payload []byte
		if m.Role == "assistant" {
			payload = agyPlannerStep(m.Text, meta)
		} else {
			payload = agyUserStep(m.Text, meta)
		}
		if _, err := db.Exec(`INSERT INTO steps
			(idx, step_type, status, has_subtrajectory, metadata, step_payload, step_format)
			VALUES (?, ?, ?, 0, ?, ?, 0)`,
			idx, stepType, agyStatusDone, meta, payload); err != nil {
			db.Close()
			return nil, err
		}
		idx++
	}
	if err := db.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

func agyCreateSchema(db *sql.DB) error {
	stmts := []string{
		`PRAGMA journal_mode = DELETE`,
		`PRAGMA user_version = 1`,
		`CREATE TABLE trajectory_meta (
			trajectory_id text,
			cascade_id text,
			trajectory_type integer,
			source integer,
			PRIMARY KEY (trajectory_id)
		)`,
		`CREATE TABLE steps (
			idx integer,
			step_type integer NOT NULL DEFAULT 0,
			status integer NOT NULL DEFAULT 0,
			has_subtrajectory numeric NOT NULL DEFAULT false,
			metadata blob,
			error_details blob,
			permissions blob,
			task_details blob,
			render_info blob,
			step_payload blob,
			step_format integer NOT NULL DEFAULT 0,
			PRIMARY KEY (idx)
		)`,
		`CREATE INDEX idx_steps_status ON steps(status)`,
		`CREATE INDEX idx_steps_step_type ON steps(step_type)`,
		`CREATE TABLE gen_metadata (
			idx integer,
			data blob,
			size integer NOT NULL DEFAULT 0,
			PRIMARY KEY (idx)
		)`,
		`CREATE TABLE executor_metadata (
			idx integer,
			data blob,
			PRIMARY KEY (idx)
		)`,
		`CREATE TABLE parent_references (
			idx integer,
			data blob,
			PRIMARY KEY (idx)
		)`,
		`CREATE TABLE trajectory_metadata_blob (
			id text DEFAULT "main",
			data blob,
			PRIMARY KEY (id)
		)`,
		`CREATE TABLE battle_mode_infos (
			idx integer,
			data blob,
			PRIMARY KEY (idx)
		)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			return err
		}
	}
	return nil
}

func agyFileURI(cwd string) string {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return ""
	}
	if strings.HasPrefix(cwd, "file://") {
		return cwd
	}
	return "file://" + filepath.Clean(cwd)
}

func agyStepMeta(ts time.Time, source uint64) []byte {
	var b []byte
	b = pbAppendMsg(b, 1, pbTimestamp(ts))
	b = pbAppendVarintField(b, 3, source)
	b = pbAppendString(b, 12, newSessionID())
	return b
}

func agyUserStep(text string, meta []byte) []byte {
	var item []byte
	item = pbAppendString(item, 1, text)
	var ui []byte
	ui = pbAppendString(ui, 2, text)
	ui = pbAppendMsg(ui, 3, item)
	var b []byte
	b = pbAppendVarintField(b, 1, agyStepUser)
	b = pbAppendVarintField(b, 4, agyStatusDone)
	b = pbAppendMsg(b, 5, meta)
	b = pbAppendMsg(b, 19, ui)
	return b
}

func agyPlannerStep(text string, meta []byte) []byte {
	var pr []byte
	pr = pbAppendString(pr, 1, text)
	pr = pbAppendString(pr, 8, text)
	var b []byte
	b = pbAppendVarintField(b, 1, agyStepPlanner)
	b = pbAppendVarintField(b, 4, agyStatusDone)
	b = pbAppendMsg(b, 5, meta)
	b = pbAppendMsg(b, 20, pr)
	return b
}

func agyTrajectoryBlob(convID, cwd string, created time.Time) []byte {
	var b []byte
	if uri := agyFileURI(cwd); uri != "" {
		var ws []byte
		ws = pbAppendString(ws, 1, uri)
		ws = pbAppendString(ws, 2, uri)
		b = pbAppendMsg(b, 1, ws)
	}
	b = pbAppendMsg(b, 2, pbTimestamp(created))
	b = pbAppendString(b, 3, newSessionID())
	b = pbAppendString(b, 6, convID)
	if uri := agyFileURI(cwd); uri != "" {
		b = pbAppendString(b, 7, uri)
	}
	b = pbAppendString(b, 18, agyDefaultProjectID)
	return b
}

func pbTimestamp(t time.Time) []byte {
	if t.IsZero() {
		t = time.Now().UTC()
	}
	t = t.UTC()
	var b []byte
	sec := t.Unix()
	if sec > 0 {
		b = pbAppendVarintField(b, 1, uint64(sec))
	}
	if t.Nanosecond() > 0 {
		b = pbAppendVarintField(b, 2, uint64(t.Nanosecond()))
	}
	return b
}

func agySummaryDoc(id string, t *Transcript) map[string]any {
	preview := t.Title
	gotPreview := false
	lastIdx := -1
	lastUser := t.Updated
	steps := 0
	for i, m := range t.Messages {
		if strings.TrimSpace(m.Text) == "" {
			continue
		}
		if m.Role == "user" {
			if !gotPreview {
				preview = truncate(m.Text, 160)
				gotPreview = true
			}
			lastIdx = steps
			lastUser = msgTime(t, i)
		}
		steps++
	}
	if strings.TrimSpace(preview) == "" {
		preview = t.Title
	}
	uris, _ := json.Marshal([]string{agyFileURI(t.Cwd)})
	return map[string]any{
		"conversation_id":            id,
		"title":                      t.Title,
		"preview":                    preview,
		"step_count":                 steps,
		"last_modified_time":         agySQLTime(t.Updated),
		"workspace_uris":             string(uris),
		"status":                     "CASCADE_RUN_STATUS_IDLE",
		"source":                     "CORTEX_TRAJECTORY_SOURCE_CLI",
		"project_id":                 agyDefaultProjectID,
		"app_data_dir":               "antigravity-cli",
		"last_user_input_time":       agySQLTime(lastUser),
		"last_user_input_step_index": lastIdx,
	}
}

func agySQLTime(t time.Time) string {
	if t.IsZero() {
		t = time.Now().UTC()
	}
	// Same layout agy's sqlite driver writes: "+00:00", not "Z".
	return t.UTC().Format("2006-01-02 15:04:05.999999999-07:00")
}

// agySummariesDB builds the conversation_summaries database agy creates on
// first launch (user_version 3). Import uses it only when that file is
// absent; an existing database is updated in place so a narrower schema
// keeps working.
func agySummariesDB(id string, t *Transcript) ([]byte, error) {
	dir, err := os.MkdirTemp("", "asm-agy-sum-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "summaries.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	if err := agyCreateSummariesSchema(db); err != nil {
		db.Close()
		return nil, err
	}
	doc := agySummaryDoc(id, t)
	_, err = db.Exec(`INSERT INTO conversation_summaries (
		conversation_id, title, preview, step_count, last_modified_time, workspace_uris,
		status, source, project_id, app_data_dir, last_user_input_time, last_user_input_step_index
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		doc["conversation_id"], doc["title"], doc["preview"], doc["step_count"],
		doc["last_modified_time"], doc["workspace_uris"], doc["status"], doc["source"],
		doc["project_id"], doc["app_data_dir"], doc["last_user_input_time"],
		doc["last_user_input_step_index"])
	if err != nil {
		db.Close()
		return nil, err
	}
	if err := db.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

func agyCreateSummariesSchema(db *sql.DB) error {
	stmts := []string{
		`PRAGMA journal_mode = DELETE`,
		`PRAGMA user_version = 3`,
		`CREATE TABLE conversation_summaries (
			conversation_id text,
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
			group_id text NOT NULL DEFAULT "",
			PRIMARY KEY (conversation_id)
		)`,
		`CREATE INDEX idx_conversation_summaries_last_modified_time ON conversation_summaries(last_modified_time)`,
		`CREATE INDEX idx_conversation_summaries_last_user_input_time ON conversation_summaries(last_user_input_time)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			return err
		}
	}
	return nil
}

func keepExistingColumns(dbPath, table string, doc map[string]any) map[string]any {
	have, err := sqliteColumns(dbPath, table)
	if err != nil || len(have) == 0 {
		return doc
	}
	out := make(map[string]any, len(doc))
	for k, v := range doc {
		if have[k] {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return doc
	}
	return out
}

func sqliteColumns(dbPath, table string) (map[string]bool, error) {
	if strings.Trim(table, "abcdefghijklmnopqrstuvwxyz_") != "" {
		return nil, nil
	}
	db, err := sql.Open("sqlite", sqliteRO(dbPath))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	have := map[string]bool{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		have[name] = true
	}
	return have, rows.Err()
}

type pbField struct {
	num int
	wt  int
	v   uint64
	b   []byte
}

func pbParse(buf []byte) ([]pbField, bool) {
	var out []pbField
	i := 0
	for i < len(buf) {
		key, n, ok := pbUvarint(buf[i:])
		if !ok {
			return nil, false
		}
		i += n
		fn := int(key >> 3)
		wt := int(key & 7)
		if fn <= 0 {
			return nil, false
		}
		switch wt {
		case 0:
			v, n, ok := pbUvarint(buf[i:])
			if !ok {
				return nil, false
			}
			i += n
			out = append(out, pbField{num: fn, wt: wt, v: v})
		case 1:
			if i+8 > len(buf) {
				return nil, false
			}
			out = append(out, pbField{num: fn, wt: wt, b: append([]byte(nil), buf[i:i+8]...)})
			i += 8
		case 5:
			if i+4 > len(buf) {
				return nil, false
			}
			out = append(out, pbField{num: fn, wt: wt, b: append([]byte(nil), buf[i:i+4]...)})
			i += 4
		case 2:
			ln, n, ok := pbUvarint(buf[i:])
			if !ok || i+n+int(ln) > len(buf) {
				return nil, false
			}
			i += n
			out = append(out, pbField{num: fn, wt: wt, b: append([]byte(nil), buf[i:i+int(ln)]...)})
			i += int(ln)
		default:
			return nil, false
		}
	}
	return out, true
}

func pbUvarint(buf []byte) (uint64, int, bool) {
	var x uint64
	for i, b := range buf {
		if i > 9 {
			return 0, 0, false
		}
		x |= uint64(b&0x7f) << (7 * uint(i))
		if b&0x80 == 0 {
			return x, i + 1, true
		}
	}
	return 0, 0, false
}

func pbVar(fs []pbField, num int) (uint64, bool) {
	for _, f := range fs {
		if f.num == num && f.wt == 0 {
			return f.v, true
		}
	}
	return 0, false
}

func pbLD(fs []pbField, num int) ([]byte, bool) {
	for _, f := range fs {
		if f.num == num && f.wt == 2 {
			return f.b, true
		}
	}
	return nil, false
}

func pbLDs(fs []pbField, num int) [][]byte {
	var out [][]byte
	for _, f := range fs {
		if f.num == num && f.wt == 2 {
			out = append(out, f.b)
		}
	}
	return out
}

func pbString(fs []pbField, num int) string {
	b, ok := pbLD(fs, num)
	if !ok || !utf8.Valid(b) {
		return ""
	}
	return string(b)
}

func pbSub(fs []pbField, num int) ([]pbField, bool) {
	b, ok := pbLD(fs, num)
	if !ok {
		return nil, false
	}
	return pbParse(b)
}

func pbSubs(fs []pbField, num int) [][]pbField {
	var out [][]pbField
	for _, b := range pbLDs(fs, num) {
		sub, ok := pbParse(b)
		if ok {
			out = append(out, sub)
		}
	}
	return out
}

func pbAppendVarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

func pbAppendKey(dst []byte, field, wt int) []byte {
	return pbAppendVarint(dst, uint64(field<<3|wt))
}

func pbAppendVarintField(dst []byte, field int, v uint64) []byte {
	dst = pbAppendKey(dst, field, 0)
	return pbAppendVarint(dst, v)
}

func pbAppendBytes(dst []byte, field int, b []byte) []byte {
	dst = pbAppendKey(dst, field, 2)
	dst = pbAppendVarint(dst, uint64(len(b)))
	return append(dst, b...)
}

func pbAppendString(dst []byte, field int, s string) []byte {
	if s == "" {
		return dst
	}
	return pbAppendBytes(dst, field, []byte(s))
}

func pbAppendMsg(dst []byte, field int, body []byte) []byte {
	return pbAppendBytes(dst, field, body)
}
