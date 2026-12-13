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
	want := map[string][2]string{
		"spec": {"claude-opus-5-5", "high"}, "planner": {"claude-opus-5-5", "high"},
		"reviewer": {"claude-opus-5-5", "high"}, "security": {"claude-opus-5-5", "high"},
		"implementer": {"claude-sonnet-5-5", "medium"}, "tester": {"claude-sonnet-5-5", "medium"},
		"docs": {"claude-haiku-5-5", "low"}}
	for role, w := range want {
		if rc := c.Roles[role]; rc.Agent != "claude" || rc.Model != w[0] || rc.Effort != w[1] {
			t.Errorf("%s = %+v, want claude/%s@%s", role, rc, w[0], w[1])
		}
	}
	if c.Budget.MaxTokens != 1_000_000 || c.Pipeline.MaxParallelTasks != 3 || c.Pipeline.MaxFixIterations != 3 {
		t.Errorf("unexpected defaults: %+v %+v", c.Budget, c.Pipeline)
	}
}

func TestLayeringAndSet(t *testing.T) {
	dir := setup(t,
		"roles:\n  implementer: { agent: codex, model: gpt-5-codex, effort: high }\nbudget: { max_tokens: 5 }\n",
		"roles:\n  implementer: { model: o4 }\n  docs: { enabled: false }\n")
	c, err := Load(dir, []string{"reviewer=codex:gpt-5@xhigh", "spec.effort=max", "pipeline.max_parallel_tasks=1", "security.enabled=false"})
	if err != nil {
		t.Fatal(err)
	}
	if rc := c.Roles["implementer"]; rc.Agent != "codex" || rc.Model != "o4" || rc.Effort != "high" {
		t.Errorf("deep merge failed: %+v", rc)
	}
	if rc := c.Roles["reviewer"]; rc.Agent != "codex" || rc.Model != "gpt-5" || rc.Effort != "xhigh" {
		t.Errorf("--set role failed: %+v", rc)
	}
	if rc := c.Roles["spec"]; rc.Model != "claude-opus-5-5" || rc.Effort != "max" {
		t.Errorf("--set effort failed: %+v", rc)
	}
	if c.Roles["docs"].IsEnabled() || c.Roles["security"].IsEnabled() {
		t.Errorf("disable failed")
	}
	if c.Pipeline.MaxParallelTasks != 1 || c.Budget.MaxTokens != 5 {
		t.Errorf("scalars: %+v %+v", c.Pipeline, c.Budget)
	}
}

func TestSwitchingAgentDropsOldModelAndEffort(t *testing.T) {
	dir := setup(t, "", "roles:\n  implementer: { agent: codex }\n")
	_, err := Load(dir, []string{"tester=codex", "docs=claude"})
	if err == nil {
		t.Fatal("expected switching agent without a model to fail validation")
	}
	for _, want := range []string{`"implementer" has no model`, `"tester" has no model`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in:\n%v", want, err)
		}
	}
	if strings.Contains(err.Error(), `"docs"`) {
		t.Errorf("same agent should keep its model: %v", err)
	}

	dir = setup(t, "", "roles:\n  implementer: { agent: codex, model: gpt-5-codex }\n")
	c, err := Load(dir, []string{"tester=codex:gpt-5-codex", "docs=claude"})
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"implementer", "tester"} {
		if e := c.Roles[role].Effort; e != "" {
			t.Errorf("%s kept claude effort %q after switching to codex", role, e)
		}
	}
	if rc := c.Roles["docs"]; rc.Model != "claude-haiku-5-5" || rc.Effort != "low" {
		t.Errorf("same agent should keep model and effort, got %+v", rc)
	}
}

func TestSetKeepsAtInModelID(t *testing.T) {
	dir := setup(t, "", "")
	c, err := Load(dir, []string{"spec=claude:claude-opus-4-5@20251101", "planner=claude:claude-opus-4-5@20251101@low"})
	if err != nil {
		t.Fatal(err)
	}
	if rc := c.Roles["spec"]; rc.Model != "claude-opus-4-5@20251101" || rc.Effort != "high" {
		t.Errorf("spec = %+v", rc)
	}
	if rc := c.Roles["planner"]; rc.Model != "claude-opus-4-5@20251101" || rc.Effort != "low" {
		t.Errorf("planner = %+v", rc)
	}
}

func TestModelAndEffortValidation(t *testing.T) {
	dir := setup(t, "", `
agents:
  aider: { type: cli, agentic: true, cmd: ["aider", "--model", "{model}"] }
roles:
  spec:        { model: opus }
  planner:     { model: "sonnet[1m]" }
  reviewer:    { effort: extreme }
  implementer: { agent: codex, model: gpt-5-codex, effort: max }
  tester:      { agent: aider, model: gpt-5, effort: high }
`)
	_, err := Load(dir, nil)
	if err == nil {
		t.Fatal("expected validation errors")
	}
	for _, want := range []string{
		`"spec": model "opus" is an alias`,
		`"planner": model "sonnet[1m]" is an alias`,
		`"reviewer": effort "extreme" is not valid for claude`,
		`"implementer": effort "max" is not valid for codex`,
		`"tester" sets effort but agent "aider" has no {effort} placeholder`,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in:\n%v", want, err)
		}
	}
	// Disabled roles need no model.
	dir = setup(t, "", "roles:\n  docs: { agent: codex, enabled: false }\n")
	if _, err := Load(dir, nil); err != nil {
		t.Errorf("disabled role without model should load: %v", err)
	}
}

func TestValidation(t *testing.T) {
	dir := setup(t, "", `
agents:
  ollama: { type: cli, agentic: false, cmd: ["ollama", "run", "{model}"] }
roles:
  implementer: { agent: ollama, model: qwen3:8b }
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
