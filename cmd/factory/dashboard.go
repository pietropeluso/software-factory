package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"swf/internal/config"
	"swf/internal/dashboard"
	"swf/internal/gitx"
	"swf/internal/registry"
)

const defaultDashboardPort = 7788

const dashboardUsage = `factory dashboard — live kanban of factory runs across repositories

  factory dashboard start [--port 7788] [--open]   start the background server
  factory dashboard stop                            stop it
  factory dashboard status                          is it running, and where
  factory dashboard open                            open it in the browser
  factory dashboard serve [--port 7788]             run in the foreground (Ctrl-C to stop)
  factory dashboard repos                           list repositories shown on the board
  factory dashboard add [path]                      show a repository (default: current one)
  factory dashboard remove [path]                   stop showing a repository

Repositories are added automatically by "factory init" and "factory run".
`

type daemonInfo struct {
	PID     int       `json:"pid"`
	Port    int       `json:"port"`
	URL     string    `json:"url"`
	Started time.Time `json:"started"`
}

func daemonFile() string {
	return filepath.Join(filepath.Dir(config.GlobalPath()), "dashboard.json")
}

func readDaemon() (*daemonInfo, bool) {
	b, err := os.ReadFile(daemonFile())
	if err != nil {
		return nil, false
	}
	var d daemonInfo
	if json.Unmarshal(b, &d) != nil || d.PID <= 0 {
		return nil, false
	}
	p, err := os.FindProcess(d.PID)
	if err != nil || p.Signal(syscall.Signal(0)) != nil {
		return &d, false
	}
	return &d, true
}

func cmdDashboard(args []string) error {
	if len(args) == 0 {
		fmt.Print(dashboardUsage)
		if d, ok := readDaemon(); ok {
			fmt.Printf("\nrunning at %s (pid %d)\n", d.URL, d.PID)
		}
		return nil
	}
	sub, rest := args[0], args[1:]
	o, err := parse(rest, []string{"port"}, []string{"open"})
	if err != nil {
		return err
	}
	port := defaultDashboardPort
	if v := o.val("port"); v != "" {
		if port, err = strconv.Atoi(v); err != nil || port <= 0 || port > 65535 {
			return fmt.Errorf("--port must be a port number")
		}
	}
	switch sub {
	case "serve":
		return dashboardServe(port)
	case "start":
		return dashboardStart(port, o.bools["open"])
	case "stop":
		return dashboardStop()
	case "status":
		if d, ok := readDaemon(); ok {
			fmt.Printf("running at %s (pid %d, since %s)\n", d.URL, d.PID, d.Started.Format("2006-01-02 15:04"))
		} else {
			fmt.Println("not running. Start it with: factory dashboard start")
		}
		return nil
	case "open":
		d, ok := readDaemon()
		if !ok {
			return errors.New("the dashboard is not running. Start it with: factory dashboard start --open")
		}
		return openBrowser(d.URL)
	case "repos":
		repos, err := registry.List()
		if err != nil {
			return err
		}
		if len(repos) == 0 {
			fmt.Println("no repositories yet; they are added by \"factory init\" / \"factory run\", or \"factory dashboard add <path>\"")
		}
		for _, r := range repos {
			fmt.Println(r)
		}
		fmt.Println("# stored in", registry.Path())
		return nil
	case "add", "remove":
		path, err := repoArg(o.pos)
		if err != nil {
			return err
		}
		var changed bool
		if sub == "add" {
			changed, err = registry.Add(path)
		} else {
			changed, err = registry.Remove(path)
		}
		if err != nil {
			return err
		}
		switch {
		case sub == "add" && changed:
			fmt.Println("added", path)
		case sub == "add":
			fmt.Println("already shown:", path)
		case changed:
			fmt.Println("removed", path, "(its runs are untouched)")
		default:
			fmt.Println("not registered:", path)
		}
		return nil
	}
	return fmt.Errorf("unknown dashboard command %q\n\n%s", sub, dashboardUsage)
}

// repoArg resolves a path argument (default: the current directory) to a repository root.
func repoArg(pos []string) (string, error) {
	dir := "."
	if len(pos) > 0 {
		dir = pos[0]
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if root, err := gitx.RepoRoot(abs); err == nil {
		return root, nil
	}
	return abs, nil // allow removing a repository that no longer exists
}

func dashboardServe(port int) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	return dashboard.New(self, port).Serve(ctx)
}

func dashboardStart(port int, open bool) error {
	if d, ok := readDaemon(); ok {
		fmt.Printf("already running at %s (pid %d)\n", d.URL, d.PID)
		if open {
			return openBrowser(d.URL)
		}
		return nil
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(daemonFile()), 0o755); err != nil {
		return err
	}
	logPath := filepath.Join(filepath.Dir(daemonFile()), "dashboard.log")
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer logf.Close()
	home, _ := os.UserHomeDir()
	cmd := exec.Command(self, "dashboard", "serve", "--port", strconv.Itoa(port))
	cmd.Dir = home
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := cmd.Process.Pid
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	url := fmt.Sprintf("http://127.0.0.1:%d", port)
	deadline := time.Now().Add(5 * time.Second)
	for {
		select {
		case <-exited:
			return fmt.Errorf("the dashboard exited during startup (port %d in use?). See %s", port, logPath)
		default:
		}
		if resp, err := http.Get(url + "/api/snapshot"); err == nil {
			resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the dashboard did not start in time. See %s", logPath)
		}
		time.Sleep(150 * time.Millisecond)
	}
	b, _ := json.MarshalIndent(daemonInfo{PID: pid, Port: port, URL: url, Started: time.Now()}, "", "  ")
	if err := os.WriteFile(daemonFile(), b, 0o644); err != nil {
		return err
	}
	fmt.Printf("dashboard running at %s (pid %d)\nlog: %s\nstop it with: factory dashboard stop\n", url, pid, logPath)
	if open {
		return openBrowser(url)
	}
	return nil
}

func dashboardStop() error {
	d, ok := readDaemon()
	if !ok {
		_ = os.Remove(daemonFile())
		fmt.Println("not running")
		return nil
	}
	if err := syscall.Kill(d.PID, syscall.SIGTERM); err != nil {
		return err
	}
	for i := 0; i < 50; i++ {
		if _, alive := readDaemon(); !alive {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = os.Remove(daemonFile())
	fmt.Println("dashboard stopped")
	return nil
}

func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		fmt.Println("open this in your browser:", url)
	}
	return nil
}
