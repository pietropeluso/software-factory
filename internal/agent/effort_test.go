package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"swf/internal/config"
)

// fakeBin writes a script that records its argv and prints out.
func fakeBin(t *testing.T, out string) (bin, argsFile string) {
	t.Helper()
	dir := t.TempDir()
	argsFile = filepath.Join(dir, "args")
	bin = filepath.Join(dir, "fake")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsFile + "\ncat >/dev/null\nprintf '%s' '" + out + "'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, argsFile
}

func readArgs(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestClaudePassesModelAndEffort(t *testing.T) {
	bin, args := fakeBin(t, `{"type":"result","result":"ok","usage":{}}`)
	a, _ := New("claude", config.AgentConfig{Type: "claude", Bin: bin})
	req := Request{Role: "spec", Model: "claude-opus-5-5", Effort: "xhigh", WorkDir: t.TempDir(), Prompt: "hi", ReadOnly: true, TmpDir: t.TempDir()}
	if _, err := a.Run(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	got := readArgs(t, args)
	for _, want := range []string{"--model\nclaude-opus-5-5\n", "--effort\nxhigh\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("argv missing %q:\n%s", want, got)
		}
	}
}

func TestCodexPassesEffort(t *testing.T) {
	bin, args := fakeBin(t, "")
	a, _ := New("codex", config.AgentConfig{Type: "codex", Bin: bin})
	req := Request{Role: "spec", Model: "gpt-5-codex", Effort: "high", WorkDir: t.TempDir(), Prompt: "hi", ReadOnly: true, TmpDir: t.TempDir()}
	_, _ = a.Run(context.Background(), req) // no output file: error expected, argv is what matters
	got := readArgs(t, args)
	for _, want := range []string{"-m\ngpt-5-codex\n", "-c\nmodel_reasoning_effort=\"high\"\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("argv missing %q:\n%s", want, got)
		}
	}
}

func TestCLIEffortPlaceholder(t *testing.T) {
	bin, args := fakeBin(t, "ok")
	a, _ := New("x", config.AgentConfig{Type: "cli", Cmd: []string{bin, "--model", "{model}", "--effort", "{effort}"}})
	req := Request{Role: "spec", Model: "m-1", Effort: "low", WorkDir: t.TempDir(), Prompt: "hi", TmpDir: t.TempDir()}
	if _, err := a.Run(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if got := readArgs(t, args); got != "--model\nm-1\n--effort\nlow\n" {
		t.Errorf("argv = %q", got)
	}
}
