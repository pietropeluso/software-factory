package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"swf/internal/registry"
	"swf/internal/state"
)

// setup registers a fake repository with one gated run, and a stand-in factory binary that records its arguments.
func setup(t *testing.T) (*Server, string, *state.State) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("FACTORY_CONFIG_HOME", filepath.Join(root, "cfg"))
	repo := filepath.Join(root, "repo")
	_ = os.MkdirAll(repo, 0o755)
	if _, err := registry.Add(repo); err != nil {
		t.Fatal(err)
	}
	st := &state.State{ID: "20260101-000000-demo", Repo: repo, Title: "Demo feature", Branch: "factory/demo",
		Stage: state.StageImplement, Status: state.StatusGated,
		Gate:    &state.Gate{Kind: state.GatePlan, Message: "plan ready"},
		Tasks:   map[string]*state.Task{"t1": {ID: "t1", Status: state.TaskDone}, "t2": {ID: "t2", Status: state.TaskPending}},
		Created: time.Now(),
	}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	_ = st.WriteArtifact("spec.md", "# Spec")
	_ = st.WriteArtifact("plan.json", `{"title":"Demo","tasks":[{"id":"t1","title":"One"},{"id":"t2","title":"Two","depends_on":["t1"]}]}`)
	bin := filepath.Join(root, "fake-factory")
	_ = os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \""+root+"/args\"\necho ok\n"), 0o755)
	return New(bin, 0), root, st
}

func do(t *testing.T, s *Server, method, url, body string, token bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, url, strings.NewReader(body))
	req.Host = "127.0.0.1:7788"
	if token {
		req.Header.Set("X-Factory-Token", s.token)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	return w
}

func TestSnapshotAndColumns(t *testing.T) {
	s, _, st := setup(t)
	w := do(t, s, "GET", "/api/snapshot", "", false)
	var snap Snapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil || len(snap.Repos) != 1 || len(snap.Repos[0].Runs) != 1 {
		t.Fatalf("snapshot: %v %s", err, w.Body)
	}
	c := snap.Repos[0].Runs[0]
	if c.Column != "needs_you" || c.TasksDone != 1 || c.TasksTotal != 2 || c.Activity != "Approve the plan" {
		t.Errorf("card: %+v", c)
	}
	cases := map[string]string{
		state.StageSpec: "planning", state.StageImplement: "coding", state.StageFix: "coding",
		state.StageTest: "testing", state.StageReview: "review", state.StageDocs: "review", state.StageDeliver: "shipping",
	}
	for stage, col := range cases {
		x := &state.State{Status: state.StatusRunning, Stage: stage, PID: os.Getpid(), Updated: time.Now()}
		if got := ColumnFor(x); got != col {
			t.Errorf("stage %s → %s, want %s", stage, got, col)
		}
	}
	x := &state.State{Status: state.StatusRunning, Stage: st.Stage, Updated: time.Now().Add(-time.Minute)}
	if ColumnFor(x) != "stopped" {
		t.Errorf("a running run with no worker should show as stopped (interrupted)")
	}
}

func TestDetail(t *testing.T) {
	s, _, st := setup(t)
	w := do(t, s, "GET", "/api/run?repo="+RepoKey(st.Repo)+"&id="+st.ID, "", false)
	var d Detail
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatal(err, w.Body)
	}
	if len(d.Tasks) != 2 || d.Tasks[1].Status != state.TaskPending || len(d.Roles) != 7 {
		t.Errorf("detail tasks/roles: %+v %+v", d.Tasks, d.Roles)
	}
	if strings.Join(d.Actions, ",") != "approve,revise,abort" {
		t.Errorf("actions: %v", d.Actions)
	}
}

func TestSecurity(t *testing.T) {
	s, _, st := setup(t)
	// Foreign Host header (DNS rebinding) is refused.
	req := httptest.NewRequest("GET", "/api/snapshot", nil)
	req.Host = "evil.example.com"
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Errorf("foreign host: got %d", w.Code)
	}
	// POST without the page token is refused.
	if w := do(t, s, "POST", "/api/action", `{"action":"approve"}`, false); w.Code != http.StatusForbidden {
		t.Errorf("missing token: got %d", w.Code)
	}
	// Only run artifacts and logs can be read.
	key := RepoKey(st.Repo)
	for _, name := range []string{"../../../etc/passwd", "state.json", "logs/../state.json", "/etc/passwd"} {
		if w := do(t, s, "GET", "/api/file?repo="+key+"&id="+st.ID+"&name="+name, "", false); w.Code == 200 {
			t.Errorf("file %q should be refused", name)
		}
	}
	if w := do(t, s, "GET", "/api/file?repo="+key+"&id="+st.ID+"&name=spec.md", "", false); w.Code != 200 || w.Body.String() != "# Spec" {
		t.Errorf("spec.md: %d %s", w.Code, w.Body)
	}
	// The page carries the token.
	if w := do(t, s, "GET", "/", "", false); !strings.Contains(w.Body.String(), s.token) {
		t.Errorf("index does not embed the token")
	}
}

func TestActionsRunTheCLI(t *testing.T) {
	s, root, st := setup(t)
	key := RepoKey(st.Repo)
	args := func() string { b, _ := os.ReadFile(filepath.Join(root, "args")); return strings.TrimSpace(string(b)) }

	if w := do(t, s, "POST", "/api/action", `{"repo":"`+key+`","id":"`+st.ID+`","action":"revise","feedback":"smaller tasks"}`, true); w.Code != 200 {
		t.Fatalf("revise: %d %s", w.Code, w.Body)
	}
	if got := args(); got != "revise\n"+st.ID+"\nsmaller tasks" {
		t.Errorf("revise args: %q", got)
	}
	if w := do(t, s, "POST", "/api/action", `{"repo":"`+key+`","id":"`+st.ID+`","action":"revise"}`, true); w.Code != 400 {
		t.Errorf("revise without feedback should fail, got %d", w.Code)
	}
	if w := do(t, s, "POST", "/api/action", `{"repo":"`+key+`","id":"`+st.ID+`","action":"rm -rf"}`, true); w.Code != 400 {
		t.Errorf("unknown action should fail, got %d", w.Code)
	}
	if w := do(t, s, "POST", "/api/start", `{"repo":"`+key+`","kind":"prompt","text":"--set x add search","sets":["docs.enabled=false"]}`, true); w.Code != 200 {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	if got := args(); got != "run\n--set\ndocs.enabled=false\n--\n--set x add search" {
		t.Errorf("start args: %q", got)
	}
	if w := do(t, s, "POST", "/api/start", `{"repo":"`+key+`","kind":"issue","issue":"12; rm"}`, true); w.Code != 400 {
		t.Errorf("non-numeric issue should fail, got %d", w.Code)
	}
}

func TestMergedColumn(t *testing.T) {
	gh := filepath.Join(t.TempDir(), "gh")
	_ = os.WriteFile(gh, []byte("#!/bin/sh\ncase \"$*\" in *pull/1*) echo MERGED;; *) echo OPEN;; esac\n"), 0o755)
	t.Setenv("FACTORY_GH", gh)
	card := func(url string) Card {
		st := &state.State{ID: "x", Repo: t.TempDir(), Status: state.StatusDone, PRURL: url, BaseBranch: "main"}
		return CardFor("k", st)
	}
	for _, url := range []string{"https://github.com/o/r/pull/1", "https://github.com/o/r/pull/2"} {
		card(url) // the first call starts the background check
		deadline := time.Now().Add(5 * time.Second)
		for checked := false; !checked && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			prMu.Lock()
			checked = !prChecks[url].at.IsZero()
			prMu.Unlock()
		}
	}
	if c := card("https://github.com/o/r/pull/1"); c.Column != "merged" || c.Status != "merged" || c.Activity != "Merged into main" {
		t.Errorf("merged PR: %+v", c)
	}
	if c := card("https://github.com/o/r/pull/2"); c.Column != "done" {
		t.Errorf("open PR: %+v", c)
	}
}
