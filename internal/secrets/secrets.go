// Package secrets keeps the tokens you enter in Orbyte's Settings: GitHub,
// GitLab and Jira. They go to the system keychain (macOS Keychain, or the
// Secret Service keyring on Linux through secret-tool) and, only when there
// is none, to a file that only you can read. Never to settings.json.
//
// A token is passed to the keychain tools on their standard input, never as
// a command argument, so it does not show up in the process list.
package secrets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Names of the tokens Orbyte keeps.
const (
	GitHub = "github"
	GitLab = "gitlab"
	Jira   = "jira"
)

// Known reports whether name is one of the tokens Orbyte keeps.
func Known(name string) bool { return name == GitHub || name == GitLab || name == Jira }

const service = "orbyte"

// Store reads and writes tokens.
type Store struct {
	// File is the fallback file (in the data directory).
	File string
	// Keychain is the system keychain; nil picks the one for this OS.
	// Tests pass a fake, or NoKeychain.
	Keychain Keychain

	mu sync.Mutex
}

// Keychain is a place for secrets kept by the operating system.
type Keychain interface {
	Get(ctx context.Context, name string) (string, error) // ErrNotFound when absent
	Set(ctx context.Context, name, value string) error
	Delete(ctx context.Context, name string) error
	// Name is how Settings describes it: "your macOS Keychain".
	Name() string
}

// ErrNotFound: no such token.
var ErrNotFound = errors.New("not found")

// NoKeychain makes the Store use its file only (tests).
var NoKeychain Keychain = noKeychain{}

func (s *Store) keychain() Keychain {
	if s.Keychain != nil {
		return s.Keychain
	}
	if runtime.GOOS == "windows" {
		return windowsKeychain()
	}
	if runtime.GOOS == "darwin" {
		if _, err := exec.LookPath("security"); err == nil {
			return macKeychain{}
		}
	}
	if _, err := exec.LookPath("secret-tool"); err == nil {
		return secretTool{}
	}
	return noKeychain{}
}

// Get returns a saved token and where it is kept, or "" when none is saved.
func (s *Store) Get(ctx context.Context, name string) (value, where string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kc := s.keychain()
	if v, err := kc.Get(ctx, name); err == nil && v != "" {
		return v, kc.Name()
	}
	if v := s.readFile()[name]; v != "" {
		return v, s.fileName()
	}
	return "", ""
}

// Set saves a token: in the keychain when there is one that works, else in
// the file. It returns where it went. A copy left in the other place is
// removed, so there is only ever one.
func (s *Store) Set(ctx context.Context, name, value string) (string, error) {
	value = strings.TrimSpace(value)
	if !Known(name) || value == "" || strings.ContainsAny(value, "\r\n") {
		return "", fmt.Errorf("not a token")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	kc := s.keychain()
	if err := kc.Set(ctx, name, value); err == nil {
		if v, err := kc.Get(ctx, name); err == nil && v == value {
			s.removeFromFile(name)
			return kc.Name(), nil
		}
	}
	m := s.readFile()
	m[name] = value
	if err := s.writeFile(m); err != nil {
		return "", err
	}
	return s.fileName(), nil
}

// Delete removes a saved token from wherever it is kept.
func (s *Store) Delete(ctx context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.keychain().Delete(ctx, name); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	return s.removeFromFile(name)
}

func (s *Store) fileName() string {
	home, _ := os.UserHomeDir()
	if home != "" && strings.HasPrefix(s.File, home+string(os.PathSeparator)) {
		return "~" + strings.TrimPrefix(s.File, home) + " (only you can read it)"
	}
	return s.File + " (only you can read it)"
}

func (s *Store) readFile() map[string]string {
	m := map[string]string{}
	if s.File == "" {
		return m
	}
	b, err := os.ReadFile(s.File)
	if err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func (s *Store) writeFile(m map[string]string) error {
	if s.File == "" {
		return errors.New("no place to keep tokens")
	}
	if err := os.MkdirAll(filepath.Dir(s.File), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	tmp := s.File + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.File)
}

func (s *Store) removeFromFile(name string) error {
	m := s.readFile()
	if _, ok := m[name]; !ok {
		return nil
	}
	delete(m, name)
	if len(m) == 0 {
		err := os.Remove(s.File)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return s.writeFile(m)
}

// ---- keychains

type noKeychain struct{}

func (noKeychain) Get(context.Context, string) (string, error) { return "", ErrNotFound }
func (noKeychain) Set(context.Context, string, string) error   { return errors.New("no keychain") }
func (noKeychain) Delete(context.Context, string) error        { return nil }
func (noKeychain) Name() string                                { return "" }

// run runs a keychain tool with input on stdin; a keychain waiting to be
// unlocked does not hold Orbyte up for long.
func run(ctx context.Context, stdin string, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s: %v: %s", name, err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// macKeychain uses `security`. Writing goes through `security -i`, which
// reads its command from stdin, so the token is never an argument.
type macKeychain struct{}

func (macKeychain) Name() string { return "your macOS Keychain" }

func (macKeychain) Get(ctx context.Context, name string) (string, error) {
	out, err := run(ctx, "", "security", "find-generic-password", "-s", service, "-a", name, "-w")
	if err != nil {
		return "", ErrNotFound
	}
	return strings.TrimRight(out, "\n"), nil
}

func (macKeychain) Set(ctx context.Context, name, value string) error {
	cmd := fmt.Sprintf("add-generic-password -U -s %s -a %s -l %s -w %s\n", service, name, quote("Orbyte "+name+" token"), quote(value))
	_, err := run(ctx, cmd, "security", "-i")
	return err
}

func (macKeychain) Delete(ctx context.Context, name string) error {
	if _, err := run(ctx, "", "security", "delete-generic-password", "-s", service, "-a", name); err != nil {
		return ErrNotFound
	}
	return nil
}

// quote makes s one word for `security -i`.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// secretTool uses libsecret's secret-tool (GNOME Keyring, KWallet's Secret
// Service). `store` reads the secret from stdin.
type secretTool struct{}

func (secretTool) Name() string { return "your login keyring" }

func (secretTool) Get(ctx context.Context, name string) (string, error) {
	out, err := run(ctx, "", "secret-tool", "lookup", "service", service, "account", name)
	if err != nil || out == "" {
		return "", ErrNotFound
	}
	return strings.TrimRight(out, "\n"), nil
}

func (secretTool) Set(ctx context.Context, name, value string) error {
	_, err := run(ctx, value, "secret-tool", "store", "--label=Orbyte "+name+" token", "service", service, "account", name)
	return err
}

func (secretTool) Delete(ctx context.Context, name string) error {
	_, err := run(ctx, "", "secret-tool", "clear", "service", service, "account", name)
	return err
}
