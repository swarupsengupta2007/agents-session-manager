package agents

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"agents-session-manager/internal/model"
)

// Import budget. Target harnesses replay the imported history as the
// model's context, so a long session is cut down before it is written,
// the way t3code bounds a provider handoff: shorten tool calls first, then
// keep whole exchanges, newest and first ones first. Sizes are UTF-8 bytes,
// roughly four per token.
const (
	defaultImportBudget = 64 << 10
	minImportBudget     = 8 << 10
	// ImportBudgetEnv overrides the budget, in bytes.
	ImportBudgetEnv = "ASM_IMPORT_BUDGET"

	compactToolInputCap  = 300
	compactToolOutputCap = 400
	importNoteReserve    = 512
)

// importBudget is the budget from ASM_IMPORT_BUDGET, or the default. A
// value below the minimum is raised to it; an unreadable value is ignored.
func importBudget() int {
	v := strings.TrimSpace(os.Getenv(ImportBudgetEnv))
	if v == "" {
		return defaultImportBudget
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return defaultImportBudget
	}
	return max(n, minImportBudget)
}

// forImport is the transcript as target harnesses receive it: plain text
// turns within the import budget. Tool calls are text because each harness
// validates its own native tool records and a replayed call could not be
// resumed anyway.
func (t *Transcript) forImport() *Transcript {
	return t.forImportWithin(importBudget())
}

func (t *Transcript) forImportWithin(budget int) *Transcript {
	c := *t
	c.Messages = t.renderTurns(toolInputRenderCap, toolOutputRenderCap)
	if turnsSize(c.Messages) <= budget {
		return &c
	}
	c.Messages = t.renderTurns(compactToolInputCap, compactToolOutputCap)
	groups := exchanges(c.Messages)
	kept := selectExchanges(groups, budget-importNoteReserve)
	var out []Message
	for _, g := range kept {
		out = append(out, g...)
	}
	c.Messages = withImportNote(out, t.Source.Kind, len(groups)-countKept(kept), len(groups))
	return &c
}

// exchanges splits turns into a user message and the replies after it.
// Assistant turns before the first user message form their own exchange.
func exchanges(ms []Message) [][]Message {
	var out [][]Message
	for _, m := range ms {
		if m.Role == "user" || len(out) == 0 {
			out = append(out, nil)
		}
		out[len(out)-1] = append(out[len(out)-1], m)
	}
	return out
}

// selectExchanges keeps whole exchanges within budget: the last one, then
// the first, then the rest from newest to oldest, skipping any that do not
// fit. The last exchange is always kept, cut down when it alone is too big.
func selectExchanges(groups [][]Message, budget int) [][]Message {
	kept := make([][]Message, len(groups))
	if len(groups) == 0 {
		return kept
	}
	remaining := budget
	try := func(i int) {
		if kept[i] != nil {
			return
		}
		if n := turnsSize(groups[i]); n <= remaining {
			kept[i] = groups[i]
			remaining -= n
		}
	}
	last := len(groups) - 1
	try(last)
	if kept[last] == nil {
		// Leave room for the first exchange, which usually states the
		// task, when it is small next to the budget.
		reserve := 0
		if first := turnsSize(groups[0]); last > 0 && first <= remaining/4 {
			reserve = first
		}
		kept[last] = shrinkExchange(groups[last], remaining-reserve)
		remaining -= turnsSize(kept[last])
	}
	try(0)
	for i := last - 1; i > 0; i-- {
		try(i)
	}
	return kept
}

// shrinkExchange fits one exchange into budget by cutting the middle of
// each turn in proportion to its size, so the prompt's start and the
// reply's conclusion stay.
// Turns this small are kept whole.
func shrinkExchange(g []Message, budget int) []Message {
	const small = 256
	bigTotal, avail := 0, budget
	for _, m := range g {
		if len(m.Text) <= small {
			avail -= len(m.Text)
		} else {
			bigTotal += len(m.Text)
		}
	}
	out := make([]Message, len(g))
	for i, m := range g {
		if len(m.Text) > small {
			m.Text = capMiddle(m.Text, max(len(m.Text)*avail/bigTotal, small))
		}
		out[i] = m
	}
	return out
}

// withImportNote says, at the start of the history, what the budget left
// out. It goes into the first user turn, or a user turn of its own when the
// history starts with the assistant.
func withImportNote(ms []Message, kind model.Kind, omitted, total int) []Message {
	source := "the source session"
	if kind != "" {
		source = "a " + string(kind) + " session"
	}
	note := fmt.Sprintf("[Imported from %s. To fit the import budget, tool inputs and results were shortened", source)
	if omitted > 0 {
		verb := "were"
		if omitted == 1 {
			verb = "was"
		}
		note += fmt.Sprintf(" and %d of %d exchanges %s left out", omitted, total, verb)
	}
	note += ". This history is context, not a new request.]"
	if len(ms) > 0 && ms[0].Role == "user" {
		ms[0].Text = note + "\n\n" + ms[0].Text
		return ms
	}
	first := Message{Role: "user", Text: note}
	if len(ms) > 0 {
		first.Time = ms[0].Time
	}
	return append([]Message{first}, ms...)
}

func turnsSize(ms []Message) int {
	n := 0
	for _, m := range ms {
		n += len(m.Text)
	}
	return n
}

func countKept(kept [][]Message) int {
	n := 0
	for _, g := range kept {
		if g != nil {
			n++
		}
	}
	return n
}

// capMiddle keeps at most n bytes of s, counting the marker, half from
// each end, cut on rune boundaries, and says how much of the middle was
// left out.
func capMiddle(s string, n int) string {
	if len(s) <= n {
		return s
	}
	keep := max(n-len(fmt.Sprintf("\n… [%d bytes left out] …\n", len(s))), 0)
	head, tail := runeFloor(s, keep/2), runeCeil(s, len(s)-keep/2)
	if tail < head {
		tail = head
	}
	return s[:head] + fmt.Sprintf("\n… [%d bytes left out] …\n", tail-head) + s[tail:]
}

func runeFloor(s string, i int) int {
	for i > 0 && i < len(s) && !utf8.RuneStart(s[i]) {
		i--
	}
	return i
}

func runeCeil(s string, i int) int {
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return i
}
