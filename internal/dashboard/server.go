// Package dashboard serves a live, multi-repository kanban view of factory runs.
package dashboard

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"swf/internal/registry"
	"swf/internal/state"
)

//go:embed web/index.html
var webFS embed.FS

type Server struct {
	Bin   string // path to the factory binary, used to perform actions
	Port  int
	token string

	mu      sync.Mutex
	last    []byte
	clients map[chan []byte]struct{}
}

func New(bin string, port int) *Server {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return &Server{Bin: bin, Port: port, token: hex.EncodeToString(b), clients: map[chan []byte]struct{}{}}
}

// Handler returns the dashboard's HTTP handler (with host and token checks).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("GET /ws", s.ws)
	mux.HandleFunc("GET /api/snapshot", s.snapshot)
	mux.HandleFunc("GET /api/run", s.detail)
	mux.HandleFunc("GET /api/file", s.file)
	mux.HandleFunc("POST /api/action", s.action)
	mux.HandleFunc("POST /api/start", s.start)
	return s.guard(mux)
}

// Serve blocks until ctx is cancelled.
func (s *Server) Serve(ctx context.Context) error {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", s.Port))
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go s.watch(ctx)
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	log.Printf("factory dashboard listening on http://127.0.0.1:%d", s.Port)
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// guard rejects requests whose Host is not local (DNS-rebinding protection) and
// state-changing requests without the page's token (CSRF protection).
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if host != "127.0.0.1" && host != "localhost" && host != "::1" {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost && r.Header.Get("X-Factory-Token") != s.token {
			http.Error(w, "missing or invalid token", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	b, _ := webFS.ReadFile("web/index.html")
	b = bytes.Replace(b, []byte("{{TOKEN}}"), []byte(s.token), 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self' ws://127.0.0.1:* ws://localhost:*")
	_, _ = w.Write(b)
}

// ---- live updates ----

func (s *Server) watch(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		s.refresh()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// refresh rebuilds the snapshot and broadcasts it if anything changed.
func (s *Server) refresh() {
	snap, err := Build()
	if err != nil {
		log.Printf("snapshot: %v", err)
		return
	}
	b, _ := json.Marshal(snap)
	s.mu.Lock()
	defer s.mu.Unlock()
	if bytes.Equal(b, s.last) {
		return
	}
	s.last = b
	for ch := range s.clients {
		select {
		case <-ch: // drop the stale snapshot still queued; the newest one wins
		default:
		}
		ch <- b
	}
}

func (s *Server) ws(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil) // default: same-origin only
	if err != nil {
		return
	}
	defer c.CloseNow()
	ch := make(chan []byte, 1)
	s.mu.Lock()
	if s.last != nil {
		ch <- s.last
	}
	s.clients[ch] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.clients, ch)
		s.mu.Unlock()
	}()
	ctx := c.CloseRead(r.Context()) // we never read; this handles pings and close frames
	for {
		select {
		case <-ctx.Done():
			return
		case b := <-ch:
			wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := c.Write(wctx, websocket.MessageText, b)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

// ---- read API ----

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) snapshot(w http.ResponseWriter, r *http.Request) {
	snap, err := Build()
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, snap)
}

// repoByKey maps a lane key back to a registered repository path.
func repoByKey(key string) (string, error) {
	repos, err := registry.List()
	if err != nil {
		return "", err
	}
	for _, p := range repos {
		if RepoKey(p) == key {
			return p, nil
		}
	}
	return "", fmt.Errorf("unknown repository")
}

func loadRun(r *http.Request) (string, *state.State, error) {
	repo, err := repoByKey(r.URL.Query().Get("repo"))
	if err != nil {
		return "", nil, err
	}
	st, err := state.Load(repo, r.URL.Query().Get("id"))
	return repo, st, err
}

func (s *Server) detail(w http.ResponseWriter, r *http.Request) {
	repo, st, err := loadRun(r)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, BuildDetail(repo, st))
}

// file serves a run artifact or agent log as text. Only names inside the run directory are allowed.
func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	_, st, err := loadRun(r)
	if err != nil {
		http.Error(w, err.Error(), 404)
		return
	}
	name := r.URL.Query().Get("name")
	var path string
	switch {
	case strings.HasPrefix(name, "logs/") && filepath.Base(name) == strings.TrimPrefix(name, "logs/"):
		path = filepath.Join(st.LogsDir(), filepath.Base(name))
	case filepath.Base(name) == name && contains(artifactOrder, name):
		path = st.Path(name)
	default:
		http.Error(w, "not allowed", 400)
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		http.Error(w, "not found", 404)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(b)
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ---- actions (performed by running the factory CLI in the repository) ----

type actionReq struct {
	Repo     string `json:"repo"`
	ID       string `json:"id"`
	Action   string `json:"action"`
	Feedback string `json:"feedback"`
}

func (s *Server) action(w http.ResponseWriter, r *http.Request) {
	var req actionReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "bad request"})
		return
	}
	repo, err := repoByKey(req.Repo)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": err.Error()})
		return
	}
	if _, err := state.Load(repo, req.ID); err != nil {
		writeJSON(w, 404, map[string]string{"error": err.Error()})
		return
	}
	var args []string
	switch req.Action {
	case "approve", "abort", "resume":
		args = []string{req.Action, req.ID}
	case "revise":
		if strings.TrimSpace(req.Feedback) == "" {
			writeJSON(w, 400, map[string]string{"error": "feedback is required to revise"})
			return
		}
		args = []string{"revise", req.ID, req.Feedback}
	default:
		writeJSON(w, 400, map[string]string{"error": "unknown action"})
		return
	}
	s.runCLI(w, repo, args)
}

type startReq struct {
	Repo  string   `json:"repo"`
	Kind  string   `json:"kind"` // prompt | issue | spec
	Text  string   `json:"text"`
	Issue string   `json:"issue"`
	Spec  string   `json:"spec"`
	Sets  []string `json:"sets"`
}

func (s *Server) start(w http.ResponseWriter, r *http.Request) {
	var req startReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, 400, map[string]string{"error": "bad request"})
		return
	}
	repo, err := repoByKey(req.Repo)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": err.Error()})
		return
	}
	args := []string{"run"}
	switch req.Kind {
	case "issue":
		if _, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(req.Issue), "#")); err != nil {
			writeJSON(w, 400, map[string]string{"error": "issue must be a number"})
			return
		}
		args = append(args, "--issue", strings.TrimSpace(req.Issue))
	case "spec":
		if strings.TrimSpace(req.Spec) == "" {
			writeJSON(w, 400, map[string]string{"error": "spec file path is required"})
			return
		}
		args = append(args, "--spec", strings.TrimSpace(req.Spec))
	default:
		if strings.TrimSpace(req.Text) == "" {
			writeJSON(w, 400, map[string]string{"error": "describe what to build"})
			return
		}
	}
	for _, set := range req.Sets {
		if set = strings.TrimSpace(set); set != "" {
			args = append(args, "--set", set)
		}
	}
	if req.Kind != "issue" && req.Kind != "spec" {
		args = append(args, "--", req.Text) // "--" so text starting with "--" is not read as a flag
	}
	s.runCLI(w, repo, args)
}

// runCLI runs the factory binary in repo (arguments are passed directly, never through a shell).
func (s *Server) runCLI(w http.ResponseWriter, repo string, args []string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.Bin, args...)
	cmd.Dir = repo
	out, err := cmd.CombinedOutput()
	go s.refresh()
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": strings.TrimSpace(strings.TrimPrefix(string(out), "error: ")), "output": string(out)})
		return
	}
	writeJSON(w, 200, map[string]string{"output": string(out)})
}
