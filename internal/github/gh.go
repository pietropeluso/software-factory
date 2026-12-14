// Package github wraps the gh CLI for issues and pull requests.
package github

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

func bin() string {
	if b := os.Getenv("FACTORY_GH"); b != "" {
		return b
	}
	return "gh"
}

func run(dir string, args ...string) (string, error) {
	cmd := exec.Command(bin(), args...)
	cmd.Dir = dir
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("gh %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

type issue struct {
	Title    string `json:"title"`
	Body     string `json:"body"`
	URL      string `json:"url"`
	Comments []struct {
		Author struct {
			Login string `json:"login"`
		} `json:"author"`
		Body string `json:"body"`
	} `json:"comments"`
}

// IssueMarkdown fetches an issue and renders it as markdown.
func IssueMarkdown(dir string, n int) (string, error) {
	out, err := run(dir, "issue", "view", strconv.Itoa(n), "--json", "title,body,url,comments")
	if err != nil {
		return "", err
	}
	var is issue
	if err := json.Unmarshal([]byte(out), &is); err != nil {
		return "", fmt.Errorf("gh issue view: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Issue #%d: %s\n\n%s\n\n%s\n", n, is.Title, is.URL, is.Body)
	for _, c := range is.Comments {
		fmt.Fprintf(&b, "\n---\n**@%s:**\n\n%s\n", c.Author.Login, c.Body)
	}
	return b.String(), nil
}

// CreatePR opens a pull request and returns its URL.
func CreatePR(dir, base, head, title, bodyFile string, draft bool) (string, error) {
	args := []string{"pr", "create", "--base", base, "--head", head, "--title", title, "--body-file", bodyFile}
	if draft {
		args = append(args, "--draft")
	}
	out, err := run(dir, args...)
	if err != nil {
		return "", err
	}
	lines := strings.Split(out, "\n")
	return lines[len(lines)-1], nil
}

// PRMerged reports whether a pull request has been merged.
func PRMerged(dir, url string) (bool, error) {
	out, err := run(dir, "pr", "view", url, "--json", "state", "-q", ".state")
	return out == "MERGED", err
}
