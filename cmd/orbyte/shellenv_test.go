package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShellEnvReadsBashrc(t *testing.T) {
	if _, err := os.Stat("/bin/bash"); err != nil {
		t.Skip("no bash")
	}
	home := t.TempDir()
	os.WriteFile(filepath.Join(home, ".bashrc"), []byte("echo noise from bashrc\nexport ORBYTE_GITLAB_TOKEN=glpat-test\n"), 0o644)
	os.WriteFile(filepath.Join(home, ".bash_profile"), []byte(". ~/.bashrc\n"), 0o644)
	t.Setenv("SHELL", "/bin/bash")
	env, err := shellEnv([]string{"HOME=" + home, "PATH=/usr/bin:/bin", "KEEP=1"})
	if err != nil {
		t.Fatal(err)
	}
	j := strings.Join(env, "\n")
	if !strings.Contains(j, "ORBYTE_GITLAB_TOKEN=glpat-test") || !strings.Contains(j, "KEEP=1") {
		t.Fatalf("env:\n%s", j)
	}
}
