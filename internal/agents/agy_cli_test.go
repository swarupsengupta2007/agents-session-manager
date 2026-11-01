//go:build unix

package agents

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"agents-session-manager/internal/migrate"
)

// TestAgyCLIRecognizesImportedConversation runs the agy binary against a
// conversation this tool wrote. HOME is a temp directory, so the real
// ~/.gemini store is left alone. The process is killed once agy logs that
// it found the conversation; the test does not sign in.
func TestAgyCLIRecognizesImportedConversation(t *testing.T) {
	agyBin, err := exec.LookPath("agy")
	if err != nil {
		t.Skip("agy not installed")
	}
	isolateAgentHomes(t)
	home := t.TempDir()
	cwd := filepath.Join(home, "proj")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	const marker = "synthetic-agy-turn-7f3a"
	tr := &Transcript{
		Title: "Synthetic",
		Cwd:   cwd,
		Messages: []Message{
			{Role: "user", Text: marker},
			{Role: "assistant", Text: "ack " + marker},
		},
	}
	a := NewAgy(home)
	id := "eeeeeeee-1111-4222-8333-444444444444"
	plan, err := a.ImportPlan(tr, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrate.Apply(plan, filepath.Join(home, "backups")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a.summariesPath()); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(agyBin, "--conversation", id, "--print", "ping", "--print-timeout", "1s")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	env := make([]string, 0, len(os.Environ())+1)
	for _, e := range os.Environ() {
		if strings.HasPrefix(e, "HOME=") || strings.HasPrefix(e, "GEMINI_HOME=") ||
			strings.HasPrefix(e, "AGY_CLI_DISABLE_AUTO_UPDATE=") {
			continue
		}
		env = append(env, e)
	}
	// Without this agy spawns its background updater, which can replace
	// the real agy binary. Only the exact value "true" disables it.
	cmd.Env = append(env, "HOME="+home, "AGY_CLI_DISABLE_AUTO_UPDATE=true")
	cmd.Dir = cwd
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		_ = cmd.Wait()
	}()

	logDir := filepath.Join(home, ".gemini", "antigravity-cli", "log")
	found := "found conversation " + id
	missing := `conversation "` + id + `" not found`
	localMiss := "conversation " + id + " not found locally"
	deadline := time.Now().Add(8 * time.Second)
	var logText string
	for time.Now().Before(deadline) {
		logText = readTreeText(logDir)
		if strings.Contains(logText, found) || strings.Contains(logText, missing) || strings.Contains(logText, localMiss) {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	out := buf.String()
	if strings.Contains(out, "/root/.gemini") || strings.Contains(logText, "/root/.gemini") {
		t.Fatal("agy opened the real gemini home")
	}
	if strings.Contains(out, missing) || strings.Contains(logText, missing) || strings.Contains(logText, localMiss) {
		t.Fatal("agy did not open the imported conversation")
	}
	if strings.Contains(logText, "decompose step") || strings.Contains(logText, "payload arm mismatch") {
		t.Fatal("agy failed to decode the imported steps")
	}
	if !strings.Contains(logText, found) {
		t.Fatal("agy log did not record the imported conversation")
	}
}

func readTreeText(root string) string {
	var b strings.Builder
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() || info.Size() > 2<<20 {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		b.Write(data)
		b.WriteByte('\n')
		return nil
	})
	return b.String()
}
