// Package config loads the layered factory configuration:
// built-in defaults → ~/.config/factory/config.yaml → <repo>/.factory/config.yaml → --set overrides.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Roles in pipeline order.
var Roles = []string{"spec", "planner", "implementer", "tester", "reviewer", "security", "docs"}

// CodeRoles are roles that modify files and therefore need an agentic agent.
var CodeRoles = map[string]bool{"implementer": true, "tester": true, "docs": true}

// OptionalRoles can be disabled with enabled: false.
var OptionalRoles = map[string]bool{"security": true, "docs": true}

type Config struct {
	Roles    map[string]RoleConfig  `yaml:"roles"`
	Agents   map[string]AgentConfig `yaml:"agents"`
	Pipeline PipelineConfig         `yaml:"pipeline"`
	Commands Commands               `yaml:"commands"`
	Budget   Budget                 `yaml:"budget"`
	GitHub   GitHubConfig           `yaml:"github"`
}

type RoleConfig struct {
	Agent string `yaml:"agent"`
	// Model is the exact, versioned model ID (e.g. claude-opus-5-5, gpt-5-codex).
	// Required for every enabled role; aliases such as "opus" or "sonnet" are rejected.
	Model string `yaml:"model,omitempty"`
	// Effort is the reasoning level for the model. Empty means the agent's own default.
	// claude: low | medium | high | xhigh | max
	// codex:  none | minimal | low | medium | high | xhigh
	// cli:    any value, passed through the {effort} placeholder
	Effort  string `yaml:"effort,omitempty"`
	Enabled *bool  `yaml:"enabled,omitempty"`
}

func (r RoleConfig) IsEnabled() bool { return r.Enabled == nil || *r.Enabled }

// AgentConfig describes how to invoke an agent.
// type: claude | codex | cli
type AgentConfig struct {
	Type    string `yaml:"type"`
	Agentic *bool  `yaml:"agentic,omitempty"`
	// cli: command template. Placeholders: {model} {prompt_file} {output_file} {workdir}.
	// If no argument contains {prompt_file}, the prompt is sent on stdin.
	Cmd []string `yaml:"cmd,omitempty"`
	// cli: where the agent's final answer is: "stdout" (default) or "file" ({output_file}).
	Output string `yaml:"output,omitempty"`
	// Extra arguments appended to the command line (all types).
	Args []string `yaml:"args,omitempty"`
	// Extra environment variables for the agent process.
	Env map[string]string `yaml:"env,omitempty"`
	// claude: permission mode for code-writing roles (default "auto").
	PermissionMode string `yaml:"permission_mode,omitempty"`
	// codex: sandbox for code-writing roles (default "workspace-write").
	Sandbox string `yaml:"sandbox,omitempty"`
	// Binary to run instead of the default ("claude" / "codex").
	Bin string `yaml:"bin,omitempty"`
}

func (a AgentConfig) IsAgentic() bool {
	if a.Agentic != nil {
		return *a.Agentic
	}
	return a.Type == "claude" || a.Type == "codex"
}

type PipelineConfig struct {
	Gates            []string `yaml:"gates"`
	MaxFixIterations int      `yaml:"max_fix_iterations"`
	MaxParallelTasks int      `yaml:"max_parallel_tasks"`
}

type Commands struct {
	Build string `yaml:"build,omitempty"`
	Lint  string `yaml:"lint,omitempty"`
	Test  string `yaml:"test,omitempty"`
}

type Budget struct {
	// MaxTokens caps input+output tokens per run (0 = no cap).
	MaxTokens int `yaml:"max_tokens"`
}

type GitHubConfig struct {
	BaseBranch string `yaml:"base_branch,omitempty"`
	DraftPR    bool   `yaml:"draft_pr"`
	Remote     string `yaml:"remote,omitempty"`
}

// GlobalPath returns the user-level config path.
func GlobalPath() string {
	if x := os.Getenv("FACTORY_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "config.yaml")
	}
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "factory", "config.yaml")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "factory", "config.yaml")
}

// RepoPath returns the repo-level config path.
func RepoPath(repoRoot string) string { return filepath.Join(repoRoot, ".factory", "config.yaml") }

// Load builds the effective config for a repo.
func Load(repoRoot string, sets []string) (*Config, error) {
	merged := map[string]any{}
	if err := yaml.Unmarshal([]byte(DefaultYAML), &merged); err != nil {
		return nil, fmt.Errorf("built-in defaults: %w", err)
	}
	for _, p := range []string{GlobalPath(), RepoPath(repoRoot)} {
		layer, err := readLayer(p)
		if err != nil {
			return nil, err
		}
		dropStaleModels(merged, layer)
		deepMerge(merged, layer)
	}
	for _, s := range sets {
		if err := applySet(merged, s); err != nil {
			return nil, err
		}
	}
	raw, err := yaml.Marshal(merged)
	if err != nil {
		return nil, err
	}
	var c Config
	if err := yaml.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	c.addBuiltinAgents()
	return &c, c.Validate()
}

func readLayer(path string) (map[string]any, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	m := map[string]any{}
	if err := yaml.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

// dropStaleModels: when a layer switches a role to another agent without naming a model
// (or an effort), the value inherited from a lower layer belongs to the old agent and must
// not carry over.
func dropStaleModels(merged, layer map[string]any) {
	lr, _ := layer["roles"].(map[string]any)
	mr, _ := merged["roles"].(map[string]any)
	for role, v := range lr {
		l, _ := v.(map[string]any)
		m, _ := mr[role].(map[string]any)
		if l == nil || m == nil {
			continue
		}
		if agent, ok := l["agent"]; ok && agent != m["agent"] {
			for _, k := range []string{"model", "effort"} {
				if _, has := l[k]; !has {
					delete(m, k)
				}
			}
		}
	}
}

func deepMerge(dst, src map[string]any) {
	for k, v := range src {
		if sm, ok := v.(map[string]any); ok {
			if dm, ok := dst[k].(map[string]any); ok {
				deepMerge(dm, sm)
				continue
			}
		}
		dst[k] = v
	}
}

// applySet handles "--set" values:
//
//	implementer=codex:gpt-5-codex        role → agent[:model]
//	implementer=claude:claude-sonnet-5-5@high
//	                                      role → agent[:model][@effort]
//	reviewer.effort=xhigh                 role field (roles. prefix implied)
//	docs.enabled=false
//	pipeline.max_parallel_tasks=1
func applySet(m map[string]any, s string) error {
	key, val, ok := strings.Cut(s, "=")
	if !ok || key == "" {
		return fmt.Errorf("--set %q: expected key=value", s)
	}
	if isRole(key) {
		spec, effort := val, ""
		// "@effort" is a trailing word without digits, so model IDs that contain "@"
		// (Vertex snapshots such as claude-opus-4-5@20251101) are left intact.
		if i := strings.LastIndex(val, "@"); i >= 0 && !strings.ContainsAny(val[i+1:], "0123456789") {
			spec, effort = val[:i], val[i+1:]
		}
		agent, model, _ := strings.Cut(spec, ":")
		roles, _ := m["roles"].(map[string]any)
		rc, _ := roles[key].(map[string]any)
		if rc != nil && rc["agent"] != agent {
			// The old model and effort belong to the old agent.
			if model == "" {
				delete(rc, "model")
			}
			if effort == "" {
				delete(rc, "effort")
			}
		}
		path := []string{"roles", key}
		setPath(m, append(path, "agent"), agent)
		if model != "" {
			setPath(m, append(path, "model"), model)
		}
		if effort != "" {
			setPath(m, append(path, "effort"), effort)
		}
		return nil
	}
	parts := strings.Split(key, ".")
	if isRole(parts[0]) {
		parts = append([]string{"roles"}, parts...)
	}
	var v any
	if err := yaml.Unmarshal([]byte(val), &v); err != nil || v == nil {
		v = val
	}
	setPath(m, parts, v)
	return nil
}

func setPath(m map[string]any, path []string, v any) {
	for _, p := range path[:len(path)-1] {
		next, ok := m[p].(map[string]any)
		if !ok {
			next = map[string]any{}
			m[p] = next
		}
		m = next
	}
	m[path[len(path)-1]] = v
}

func isRole(s string) bool {
	for _, r := range Roles {
		if r == s {
			return true
		}
	}
	return false
}

func (c *Config) addBuiltinAgents() {
	if c.Agents == nil {
		c.Agents = map[string]AgentConfig{}
	}
	for name, typ := range map[string]string{"claude": "claude", "codex": "codex"} {
		a := c.Agents[name]
		if a.Type == "" {
			a.Type = typ
		}
		c.Agents[name] = a
	}
}

// Validate checks role assignments and agent definitions.
func (c *Config) Validate() error {
	var errs []string
	for _, role := range Roles {
		rc, ok := c.Roles[role]
		if !ok || rc.Agent == "" {
			if OptionalRoles[role] && ok && !rc.IsEnabled() {
				continue
			}
			errs = append(errs, fmt.Sprintf("role %q has no agent", role))
			continue
		}
		if !rc.IsEnabled() && !OptionalRoles[role] {
			errs = append(errs, fmt.Sprintf("role %q cannot be disabled", role))
		}
		ac, ok := c.Agents[rc.Agent]
		if !ok {
			errs = append(errs, fmt.Sprintf("role %q uses unknown agent %q", role, rc.Agent))
			continue
		}
		if CodeRoles[role] && rc.IsEnabled() && !ac.IsAgentic() {
			errs = append(errs, fmt.Sprintf("role %q writes code and needs an agentic agent; %q is text-only", role, rc.Agent))
		}
		if rc.IsEnabled() {
			errs = append(errs, validateModel(role, rc, ac)...)
		}
	}
	for name, a := range c.Agents {
		switch a.Type {
		case "claude", "codex":
		case "cli":
			if len(a.Cmd) == 0 {
				errs = append(errs, fmt.Sprintf("agent %q: type cli needs cmd", name))
			}
			if a.Output != "" && a.Output != "stdout" && a.Output != "file" {
				errs = append(errs, fmt.Sprintf("agent %q: output must be stdout or file", name))
			}
		default:
			errs = append(errs, fmt.Sprintf("agent %q: unknown type %q (claude, codex, cli)", name, a.Type))
		}
	}
	for _, g := range c.Pipeline.Gates {
		if g != "plan" && g != "pre_pr" {
			errs = append(errs, fmt.Sprintf("pipeline.gates: unknown gate %q (plan, pre_pr)", g))
		}
	}
	if c.Pipeline.MaxParallelTasks < 1 {
		errs = append(errs, "pipeline.max_parallel_tasks must be >= 1")
	}
	if c.Pipeline.MaxFixIterations < 0 {
		errs = append(errs, "pipeline.max_fix_iterations must be >= 0")
	}
	if len(errs) > 0 {
		sort.Strings(errs)
		return fmt.Errorf("invalid config:\n  - %s", strings.Join(errs, "\n  - "))
	}
	return nil
}

// EffortLevels lists the reasoning levels each built-in agent type accepts.
var EffortLevels = map[string][]string{
	"claude": {"low", "medium", "high", "xhigh", "max"},
	"codex":  {"none", "minimal", "low", "medium", "high", "xhigh"},
}

// validateModel checks that a role names an exact model version and a reasoning
// level its agent understands.
func validateModel(role string, rc RoleConfig, ac AgentConfig) []string {
	var errs []string
	switch {
	case rc.Model == "":
		errs = append(errs, fmt.Sprintf("role %q has no model: set the exact model version (e.g. claude-opus-5-5, gpt-5-codex)", role))
	case !isVersionedModel(ac.Type, rc.Model):
		errs = append(errs, fmt.Sprintf("role %q: model %q is an alias, not an exact version (e.g. claude-opus-5-5, claude-sonnet-5-5, claude-haiku-5-5)", role, rc.Model))
	}
	if rc.Effort != "" {
		if levels, ok := EffortLevels[ac.Type]; ok && !contains(levels, rc.Effort) {
			errs = append(errs, fmt.Sprintf("role %q: effort %q is not valid for %s agents (%s)", role, rc.Effort, ac.Type, strings.Join(levels, ", ")))
		}
		if ac.Type == "cli" && !usesPlaceholder(ac, "{effort}") {
			errs = append(errs, fmt.Sprintf("role %q sets effort but agent %q has no {effort} placeholder in cmd or args", role, rc.Agent))
		}
	}
	return errs
}

// isVersionedModel reports whether a model name pins a version rather than naming a
// moving alias. A versioned name carries a version number; for Claude it must also be
// a full model ID (claude-…), which rejects aliases such as "opus", "sonnet[1m]" or "best".
func isVersionedModel(agentType, model string) bool {
	if !strings.ContainsAny(model, "0123456789") {
		return false
	}
	if agentType == "claude" {
		return strings.Contains(model, "claude-") && !strings.Contains(model, "[")
	}
	return true
}

func usesPlaceholder(a AgentConfig, p string) bool {
	for _, s := range append(append([]string{}, a.Cmd...), a.Args...) {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// HasGate reports whether a gate kind is enabled.
func (c *Config) HasGate(kind string) bool {
	for _, g := range c.Pipeline.Gates {
		if g == kind {
			return true
		}
	}
	return false
}

// YAML renders the effective config.
func (c *Config) YAML() string {
	b, _ := yaml.Marshal(c)
	return string(b)
}
