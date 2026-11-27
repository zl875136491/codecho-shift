package gitstate

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureGitInfoExcludeWorktreeSupport(t *testing.T) {
	mainDir := t.TempDir()
	if out, err := exec.Command("git", "-C", mainDir, "init", "-b", "main").CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v (%s)", err, out)
	}
	_ = exec.Command("git", "-C", mainDir, "config", "user.name", "Tester").Run()
	_ = exec.Command("git", "-C", mainDir, "config", "user.email", "test@example.com").Run()
	if err := os.WriteFile(filepath.Join(mainDir, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("git", "-C", mainDir, "add", "README.md").Run(); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", mainDir, "commit", "-m", "init").CombinedOutput(); err != nil {
		t.Fatalf("commit failed: %v (%s)", err, out)
	}

	wtDir := filepath.Join(t.TempDir(), "wt1")
	if out, err := exec.Command("git", "-C", mainDir, "worktree", "add", "-b", "feat/shift", wtDir).CombinedOutput(); err != nil {
		t.Fatalf("worktree add failed: %v (%s)", err, out)
	}

	if err := EnsureGitInfoExclude(wtDir, ".codaway/", ".codecho/"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(wtDir, ".codaway"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, ".codaway", "shift_info.yaml"), []byte("version: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stOut, err := exec.Command("git", "-C", wtDir, "status", "--porcelain").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(stOut)) != "" {
		t.Fatalf("expected clean worktree git status, got:\n%s", stOut)
	}
}
