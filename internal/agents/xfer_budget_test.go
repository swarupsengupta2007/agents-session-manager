package agents

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"agents-session-manager/internal/model"
)

func budgetTranscript(exchanges, replyBytes int) *Transcript {
	t := &Transcript{Source: model.Session{Kind: model.Claude}}
	at := time.Unix(1_800_000_000, 0).UTC()
	for i := 0; i < exchanges; i++ {
		t.Messages = append(t.Messages,
			Message{Role: "user", Text: fmt.Sprintf("question %d", i), Time: at},
			Message{Role: "assistant", Text: fmt.Sprintf("answer %d ", i) + strings.Repeat("x", replyBytes), Time: at},
		)
	}
	return t
}

func TestImportBudgetLeavesSmallTranscriptAlone(t *testing.T) {
	tr := budgetTranscript(3, 100)
	got := tr.forImportWithin(defaultImportBudget).Messages
	if len(got) != 6 || got[0].Text != "question 0" {
		t.Fatalf("got %+v", got)
	}
}

func TestImportBudgetShortensToolsFirst(t *testing.T) {
	tr := budgetTranscript(1, 10)
	tr.Messages[1].Tools = []ToolCall{{Name: "Bash", Input: "cat big", Output: strings.Repeat("o", 2900)}}
	for i := 0; i < 5; i++ {
		tr.Messages = append(tr.Messages, Message{Role: "user", Text: fmt.Sprintf("more %d", i)},
			Message{Role: "assistant", Text: "ok", Tools: []ToolCall{{Name: "Read", Output: strings.Repeat("r", 2900)}}})
	}
	full := turnsSize(tr.renderTurns(toolInputRenderCap, toolOutputRenderCap))
	budget := full - 1000
	if budget < importNoteReserve+turnsSize(tr.renderTurns(compactToolInputCap, compactToolOutputCap)) {
		t.Fatal("test transcript too small")
	}
	got := tr.forImportWithin(budget).Messages
	if len(got) != len(tr.Messages) {
		t.Fatalf("dropped turns: %d of %d", len(got), len(tr.Messages))
	}
	if turnsSize(got) > budget {
		t.Fatalf("size %d over budget %d", turnsSize(got), budget)
	}
	if !strings.HasPrefix(got[0].Text, "[Imported from a claude session. To fit the import budget, tool inputs and results were shortened. ") ||
		!strings.HasSuffix(got[0].Text, "\n\nquestion 0") {
		t.Fatalf("note = %q", got[0].Text)
	}
	if !strings.Contains(got[1].Text, "more bytes truncated") {
		t.Fatal("tool output not shortened")
	}
}

func TestImportBudgetKeepsLastFirstThenNewest(t *testing.T) {
	tr := budgetTranscript(10, 2000) // about 2 KB per exchange
	got := tr.forImportWithin(importNoteReserve + 4*2100).Messages
	var asked []string
	for i, m := range got {
		want := "user"
		if i%2 == 1 {
			want = "assistant"
		}
		if m.Role != want {
			t.Fatalf("turn %d is %s; roles must still alternate", i, m.Role)
		}
		if m.Role == "user" {
			asked = append(asked, m.Text[strings.LastIndex(m.Text, "question"):])
		}
	}
	if strings.Join(asked, ",") != "question 0,question 7,question 8,question 9" {
		t.Fatalf("kept %v", asked)
	}
	if !strings.Contains(got[0].Text, "and 6 of 10 exchanges were left out") {
		t.Fatalf("note = %q", got[0].Text)
	}
}

func TestImportBudgetCutsAnOversizedLastExchange(t *testing.T) {
	tr := budgetTranscript(2, 100)
	tr.Messages[3].Text = "start " + strings.Repeat("é", 20_000) + " conclusion"
	budget := minImportBudget
	got := tr.forImportWithin(budget).Messages
	if turnsSize(got) > budget {
		t.Fatalf("size %d over budget %d", turnsSize(got), budget)
	}
	last := got[len(got)-1].Text
	if !strings.HasPrefix(last, "start ") || !strings.HasSuffix(last, " conclusion") ||
		!strings.Contains(last, "bytes left out") || !utf8.ValidString(last) {
		t.Fatalf("last reply not cut cleanly: %q…", last[:40])
	}
	if !strings.Contains(got[0].Text, "question 0") {
		t.Fatal("first exchange dropped although it fits")
	}
}

func TestImportBudgetNoteWithoutLeadingUser(t *testing.T) {
	tr := &Transcript{Messages: []Message{{Role: "assistant", Text: strings.Repeat("a", 9000)}}}
	got := tr.forImportWithin(minImportBudget).Messages
	if len(got) != 2 || got[0].Role != "user" || !strings.HasPrefix(got[0].Text, "[Imported from the source session.") {
		t.Fatalf("got %+v", got)
	}
}

func TestImportBudgetEnv(t *testing.T) {
	for _, c := range []struct {
		env  string
		want int
	}{
		{"", defaultImportBudget},
		{"200000", 200000},
		{"10", minImportBudget},
		{"lots", defaultImportBudget},
		{"-5", defaultImportBudget},
	} {
		t.Setenv(ImportBudgetEnv, c.env)
		if got := importBudget(); got != c.want {
			t.Fatalf("%s=%q: budget %d, want %d", ImportBudgetEnv, c.env, got, c.want)
		}
	}
}
