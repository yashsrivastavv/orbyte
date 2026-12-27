package secrets

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type fakeKeychain struct {
	m    map[string]string
	fail bool
}

func (f *fakeKeychain) Name() string { return "the test keychain" }
func (f *fakeKeychain) Get(_ context.Context, n string) (string, error) {
	if v, ok := f.m[n]; ok {
		return v, nil
	}
	return "", ErrNotFound
}
func (f *fakeKeychain) Set(_ context.Context, n, v string) error {
	if f.fail {
		return errors.New("locked")
	}
	f.m[n] = v
	return nil
}
func (f *fakeKeychain) Delete(_ context.Context, n string) error { delete(f.m, n); return nil }

func TestKeychainFirst(t *testing.T) {
	ctx := context.Background()
	kc := &fakeKeychain{m: map[string]string{}}
	s := &Store{File: filepath.Join(t.TempDir(), "secrets.json"), Keychain: kc}
	where, err := s.Set(ctx, GitLab, "  glpat-abc \n")
	if err != nil || where != "the test keychain" || kc.m[GitLab] != "glpat-abc" {
		t.Fatalf("set: %q %v %v", where, err, kc.m)
	}
	if _, err := os.Stat(s.File); !os.IsNotExist(err) {
		t.Fatal("no file should be written when the keychain works")
	}
	if v, w := s.Get(ctx, GitLab); v != "glpat-abc" || w != "the test keychain" {
		t.Fatalf("get %q %q", v, w)
	}
	if err := s.Delete(ctx, GitLab); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.Get(ctx, GitLab); v != "" {
		t.Fatalf("still there: %q", v)
	}
}

// No working keychain: a file only you can read, and the copy moves to the
// keychain once one works.
func TestFileWhenNoKeychain(t *testing.T) {
	ctx := context.Background()
	kc := &fakeKeychain{m: map[string]string{}, fail: true}
	dir := filepath.Join(t.TempDir(), "data")
	s := &Store{File: filepath.Join(dir, "secrets.json"), Keychain: kc}
	where, err := s.Set(ctx, Jira, "atl-1")
	if err != nil || !strings.Contains(where, "only you can read it") {
		t.Fatalf("set: %q %v", where, err)
	}
	fi, err := os.Stat(s.File)
	if err != nil || fi.Mode().Perm() != 0o600 && runtime.GOOS != "windows" {
		t.Fatalf("file mode %v %v", fi, err)
	}
	if v, _ := s.Get(ctx, Jira); v != "atl-1" {
		t.Fatalf("get %q", v)
	}
	kc.fail = false
	if where, _ := s.Set(ctx, Jira, "atl-2"); where != "the test keychain" {
		t.Fatalf("moved to %q", where)
	}
	if _, err := os.Stat(s.File); !os.IsNotExist(err) {
		t.Fatal("the file copy should be gone")
	}
}

func TestRejects(t *testing.T) {
	s := &Store{File: filepath.Join(t.TempDir(), "s.json"), Keychain: NoKeychain}
	for _, c := range [][2]string{{"aws", "x"}, {GitHub, ""}, {GitHub, "a\nb"}} {
		if _, err := s.Set(context.Background(), c[0], c[1]); err == nil {
			t.Fatalf("accepted %q", c)
		}
	}
}

func TestQuote(t *testing.T) {
	if got := quote(`a"b\c d`); got != `"a\"b\\c d"` {
		t.Fatal(got)
	}
}
