package agents

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"agents-session-manager/internal/model"
)

func (c *Claude) Extract(s model.Session) (*Transcript, error) {
	t := &Transcript{Title: s.Title, Cwd: s.Cwd, Model: s.Model, Created: s.CreatedAt, Updated: s.UpdatedAt}
	f, err := os.Open(s.File)
	if err != nil {
		return t, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for sc.Scan() {
		var rec map[string]any
		if json.Unmarshal(sc.Bytes(), &rec) != nil {
			continue
		}
		if meta, _ := rec["isMeta"].(bool); meta {
			continue
		}
		// Claude Code's own error notices ("Login expired · Please run
		// /login") and subagent sidechains are not turns of this chat.
		if apiErr, _ := rec["isApiErrorMessage"].(bool); apiErr {
			continue
		}
		if side, _ := rec["isSidechain"].(bool); side {
			continue
		}
		typ, _ := rec["type"].(string)
		if typ != "user" && typ != "assistant" {
			continue
		}
		ts := parseTime(asString(rec["timestamp"]))
		content := rec["content"]
		if m, ok := rec["message"].(map[string]any); ok {
			content = m["content"]
		}
		modelName := ""
		if typ == "assistant" {
			modelName = claudeModelOf(rec)
		}
		t.addClaudeContent(typ, content, modelName, ts)
	}
	return t, sc.Err()
}

// addClaudeContent adds one Claude record. Claude writes each content block
// of a reply as its own record, and tool results come back inside user
// records, so blocks are handled in order: text is a turn, tool_use is a
// call on the current assistant message, tool_result fills that call in.
// Thinking and image blocks are left out.
func (t *Transcript) addClaudeContent(role string, content any, model string, ts time.Time) {
	var text strings.Builder
	flush := func() {
		if role == "assistant" {
			t.addJoined(role, text.String(), model, ts)
		} else {
			t.add(role, text.String(), model, ts)
		}
		text.Reset()
	}
	switch c := content.(type) {
	case string:
		text.WriteString(c)
	case []any:
		for _, block := range c {
			bm, ok := block.(map[string]any)
			if !ok {
				continue
			}
			switch bt, _ := bm["type"].(string); bt {
			case "", "text":
				if s, _ := bm["text"].(string); strings.TrimSpace(s) != "" {
					if text.Len() > 0 {
						text.WriteByte('\n')
					}
					text.WriteString(s)
				}
			case "tool_use", "server_tool_use":
				if role != "assistant" {
					continue
				}
				flush()
				t.addTool(ToolCall{
					ID:    asString(bm["id"]),
					Name:  asString(bm["name"]),
					Input: compactJSON(bm["input"]),
				}, model, ts)
			case "tool_result":
				isErr, _ := bm["is_error"].(bool)
				t.setToolResult(asString(bm["tool_use_id"]), claudeResultText(bm["content"]), isErr)
			}
		}
	}
	flush()
}

var systemReminderRE = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)

// claudeResultText is the text of a tool_result: a string or text blocks,
// with images noted and harness reminders removed.
func claudeResultText(v any) string {
	var out string
	switch c := v.(type) {
	case string:
		out = c
	case []any:
		var b strings.Builder
		for _, block := range c {
			bm, ok := block.(map[string]any)
			if !ok {
				continue
			}
			s := ""
			switch bt, _ := bm["type"].(string); bt {
			case "", "text":
				s, _ = bm["text"].(string)
			case "image":
				s = "[image]"
			}
			if s == "" {
				continue
			}
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(s)
		}
		out = b.String()
	default:
		out = jsonText(v)
	}
	return strings.TrimSpace(systemReminderRE.ReplaceAllString(out, ""))
}

func (c *Codex) Extract(s model.Session) (*Transcript, error) {
	t := &Transcript{Title: s.Title, Cwd: s.Cwd, Model: s.Model, Created: s.CreatedAt, Updated: s.UpdatedAt}
	f, err := os.Open(s.File)
	if err != nil {
		return t, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		var env struct {
			Timestamp string `json:"timestamp"`
			Type      string `json:"type"`
			Payload   struct {
				Type      string `json:"type"`
				Role      string `json:"role"`
				Message   string `json:"message"`
				Content   any    `json:"content"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
				Input     string `json:"input"`
				CallID    string `json:"call_id"`
				Output    any    `json:"output"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &env) != nil {
			continue
		}
		ts := parseTime(env.Timestamp)
		switch {
		case env.Type == "event_msg" && env.Payload.Type == "user_message":
			t.add("user", env.Payload.Message, "", ts)
		case env.Type == "event_msg" && env.Payload.Type == "agent_message":
			t.add("assistant", env.Payload.Message, "", ts)
		case env.Type == "response_item" && (env.Payload.Type == "message" || env.Payload.Type == ""):
			role := env.Payload.Role
			if role == "user" || role == "assistant" {
				t.add(role, jsonText(env.Payload.Content), "", ts)
			}
		case env.Type == "response_item" && (env.Payload.Type == "function_call" || env.Payload.Type == "custom_tool_call"):
			input := env.Payload.Arguments
			if input == "" {
				input = env.Payload.Input
			}
			t.addTool(ToolCall{ID: env.Payload.CallID, Name: env.Payload.Name, Input: input}, "", ts)
		case env.Type == "response_item" && (env.Payload.Type == "function_call_output" || env.Payload.Type == "custom_tool_call_output"):
			out, ok := env.Payload.Output.(string)
			if !ok {
				out = jsonText(env.Payload.Output)
			}
			t.setToolResult(env.Payload.CallID, out, false)
		}
	}
	return t, sc.Err()
}

func (g *Grok) Extract(s model.Session) (*Transcript, error) {
	t := &Transcript{Title: s.Title, Cwd: s.Cwd, Model: s.Model, Created: s.CreatedAt, Updated: s.UpdatedAt}
	path := s.File
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		path = filepath.Join(path, "chat_history.jsonl")
	}
	f, err := os.Open(path)
	if err != nil {
		return t, nil // title-only is fine; TransferPlan fills from Title
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for sc.Scan() {
		var rec map[string]any
		if json.Unmarshal(sc.Bytes(), &rec) != nil {
			continue
		}
		typ, _ := rec["type"].(string)
		switch typ {
		case "user":
			t.add("user", jsonText(rec["content"]), "", time.Time{})
		case "assistant":
			t.add("assistant", jsonText(rec["content"]), t.Model, time.Time{})
		}
	}
	return t, sc.Err()
}

func (q *Qwen) Extract(s model.Session) (*Transcript, error) {
	t := &Transcript{Title: s.Title, Cwd: s.Cwd, Model: s.Model, Created: s.CreatedAt, Updated: s.UpdatedAt}
	path := s.File
	if strings.HasSuffix(path, ".runtime.json") {
		return t, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return t, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for sc.Scan() {
		var rec map[string]any
		if json.Unmarshal(sc.Bytes(), &rec) != nil {
			continue
		}
		typ, _ := rec["type"].(string)
		if typ != "user" && typ != "assistant" {
			continue
		}
		text := jsonText(rec["message"])
		modelName, _ := rec["model"].(string)
		t.add(typ, text, modelName, parseTime(asString(rec["timestamp"])))
	}
	return t, sc.Err()
}

func (m *Muse) Extract(s model.Session) (*Transcript, error) {
	t := &Transcript{Title: s.Title, Cwd: s.Cwd, Model: s.Model, Created: s.CreatedAt, Updated: s.UpdatedAt}
	path := s.File
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		path = filepath.Join(path, "session.jsonl")
	}
	f, err := os.Open(path)
	if err != nil {
		return t, nil
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if !bytes.Contains(line, []byte("user_intent")) && !bytes.Contains(line, []byte("model_messages")) {
			continue
		}
		var rec struct {
			PayloadType string `json:"payload_type"`
			RecordedAt  int64  `json:"recorded_at"`
		}
		if json.Unmarshal(line, &rec) != nil {
			continue
		}
		ts := time.Time{}
		if rec.RecordedAt > 0 {
			ts = time.UnixMicro(rec.RecordedAt)
		}
		if strings.Contains(rec.PayloadType, "user_intent.accepted") {
			t.add("user", musePromptFromLine(line), "", ts)
		}
	}
	return t, sc.Err()
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}
