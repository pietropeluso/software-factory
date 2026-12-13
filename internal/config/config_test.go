package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setup(t *testing.T, global, repo string) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("FACTORY_CONFIG_HOME", filepath.Join(root, "global"))
	if global != "" {
		_ = os.MkdirAll(filepath.Join(root, "global"), 0o755)
		_ = os.WriteFile(filepath.Join(root, "global", "config.yaml"), []byte(global), 0o644)
	}
	r := filepath.Join(root, "repo")
	if repo != "" {
		_ = os.MkdirAll(filepath.Join(r, ".factory"), 0o755)
		_ = os.WriteFile(filepath.Join(r, ".factory", "config.yaml"), []byte(repo), 0o644)
	}
	return r
}

func TestDefaults(t *testing.T) {
	c, err := Load(setup(t, "", ""), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"spec": "opus", "planner": "opus", "reviewer": "opus", "security": "opus",
		"implementer": "sonnet", "tester": "sonnet", "docs": "haiku"}
	for role, model := range want {
		if rc := c.Roles[role]; rc.Agent != "claude" || rc.Model != model {
			t.Errorf("%s = %+v, want claude/%s", role, rc, model)
		}
	}
	if c.Budget.MaxTokens != 1_000_000 || c.Pipeline.MaxParallelTasks != 3 || c.Pipeline.MaxFixIterations != 3 {
		t.Errorf("unexpected defaults: %+v %+v", c.Budget, c.Pipeline)
	}
}

func TestLayeringAndSet(t *testing.T) {
	dir := setup(t,
		"roles:\n  implementer: { agent: codex, model: gpt-5-codex }\nbudget: { max_tokens: 5 }\n",
		"roles:\n  implementer: { model: o4 }\n  docs: { enabled: false }\n")
	c, err := Load(dir, []string{"reviewer=codex:gpt-5", "pipeline.max_parallel_tasks=1", "security.enabled=false"})
	if err != nil {
		t.Fatal(err)
	}
	if rc := c.Roles["implementer"]; rc.Agent != "codex" || rc.Model != "o4" {
		t.Errorf("deep merge failed: %+v", rc)
	}
	if rc := c.Roles["reviewer"]; rc.Agent != "codex" || rc.Model != "gpt-5" {
		t.Errorf("--set role failed: %+v", rc)
	}
	if c.Roles["docs"].IsEnabled() || c.Roles["security"].IsEnabled() {
		t.Errorf("disable failed")
	}
	if c.Pipeline.MaxParallelTasks != 1 || c.Budget.MaxTokens != 5 {
		t.Errorf("scalars: %+v %+v", c.Pipeline, c.Budget)
	}
}

func TestSwitchingAgentDropsOldModel(t *testing.T) {
	dir := setup(t, "", "roles:\n  implementer: { agent: codex }\n")
	c, err := Load(dir, []string{"tester=codex", "docs=claude"})
	if err != nil {
		t.Fatal(err)
	}
	if m := c.Roles["implementer"].Model; m != "" {
		t.Errorf("implementer kept claude model %q after switching to codex", m)
	}
	if m := c.Roles["tester"].Model; m != "" {
		t.Errorf("tester kept model %q after --set tester=codex", m)
	}
	if m := c.Roles["docs"].Model; m != "haiku" {
		t.Errorf("same agent should keep its model, got %q", m)
	}
}

func TestValidation(t *testing.T) {
	dir := setup(t, "", `
agents:
  ollama: { type: cli, agentic: false, cmd: ["ollama", "run", "{model}"] }
roles:
  implementer: { agent: ollama, model: qwen3 }
  spec: { agent: nope }
  planner: { enabled: false }
`)
	_, err := Load(dir, nil)
	if err == nil {
		t.Fatal("expected validation errors")
	}
	for _, want := range []string{"needs an agentic agent", "unknown agent \"nope\"", "\"planner\" cannot be disabled"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in:\n%v", want, err)
		}
	}
}
