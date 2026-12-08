package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Cloning a repository you don't have yet, so Orbyte can make agents'
// worktrees from it. Clones live under <data>/repos/<host>/<owner>/<name>
// and use your own git login (credential helper, SSH agent); git is never
// allowed to ask for a password.

var cloneMu sync.Mutex

var (
	scpLike  = regexp.MustCompile(`^[A-Za-z0-9._-]+@([A-Za-z0-9.-]+):([A-Za-z0-9._~/-]+?)(?:\.git)?/?$`)
	urlLike  = regexp.MustCompile(`^(https?|ssh)://(?:[^@/\s]+@)?([A-Za-z0-9.-]+)(?::\d+)?/([A-Za-z0-9._~/-]+?)(?:\.git)?/?$`)
	bareLike = regexp.MustCompile(`^([A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+)/([A-Za-z0-9._~-]+/[A-Za-z0-9._~/-]+?)(?:\.git)?/?$`)
)

// CloneTarget checks a repository address and returns the URL to clone and
// where the clone goes under root. "github.com/acme/api" (no scheme) means
// scheme://github.com/acme/api.git, with scheme "https" unless given.
func CloneTarget(raw, root, scheme string) (url, dir string, err error) {
	raw = strings.TrimSpace(raw)
	if scheme == "" {
		scheme = "https"
	}
	var host, path string
	switch {
	case strings.HasPrefix(raw, "-"):
		return "", "", errors.New("not a repository address")
	case urlLike.MatchString(raw):
		m := urlLike.FindStringSubmatch(raw)
		host, path, url = m[2], m[3], raw
	case scpLike.MatchString(raw):
		m := scpLike.FindStringSubmatch(raw)
		host, path, url = m[1], m[2], raw
	case bareLike.MatchString(raw):
		m := bareLike.FindStringSubmatch(raw)
		host, path = m[1], m[2]
		url = scheme + "://" + host + "/" + path + ".git"
	default:
		return "", "", fmt.Errorf("%q is not a repository address: use https://host/owner/repo, git@host:owner/repo or host/owner/repo", raw)
	}
	path = strings.Trim(path, "/")
	if !strings.Contains(path, "/") || strings.Contains(path, "..") {
		return "", "", fmt.Errorf("%q needs an owner and a name, such as github.com/acme/api", raw)
	}
	return url, filepath.Join(root, strings.ToLower(host), filepath.FromSlash(path)), nil
}

// Clone clones url into dir (made by CloneTarget). If dir already holds a
// clone, it is reused as it is.
func Clone(ctx context.Context, url, dir string) error {
	cloneMu.Lock()
	defer cloneMu.Unlock()
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		return nil
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s already exists and is not a git repository", dir)
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "clone", "--quiet", "--", url, dir)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if os.Getenv("GIT_SSH_COMMAND") == "" {
		cmd.Env = append(cmd.Env, "GIT_SSH_COMMAND=ssh -o BatchMode=yes -o ConnectTimeout=15")
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		_ = os.RemoveAll(dir) // a failed clone leaves nothing behind
		msg := strings.TrimSpace(string(out))
		switch {
		case strings.Contains(msg, "could not read Username") || strings.Contains(msg, "Authentication failed") || strings.Contains(msg, "terminal prompts disabled"):
			return fmt.Errorf("git could not sign in to clone %s. Sign in once in a terminal (git clone %s), or use the SSH address (git@host:owner/repo)", url, url)
		case strings.Contains(msg, "Permission denied (publickey)"):
			return fmt.Errorf("your SSH key was refused for %s. Add it to your code host, or use the https address", url)
		case strings.Contains(msg, "not found") || strings.Contains(msg, "does not exist"):
			return fmt.Errorf("%s was not found, or your account can't see it", url)
		case ctx.Err() != nil:
			return fmt.Errorf("cloning %s took longer than 15 minutes; clone it yourself and choose its folder", url)
		}
		return fmt.Errorf("git clone %s: %s", url, msg)
	}
	return nil
}
