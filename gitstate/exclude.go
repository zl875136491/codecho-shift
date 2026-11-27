package gitstate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	codechoGitignoreLine = ".codecho/"
	codawayExcludeLine   = ".codaway/"
)

// EnsureCodechoGitignore keeps Codaway's local state directories ignored via
// .git/info/exclude (never modifying tracked .gitignore files).
func EnsureCodechoGitignore(workDir string) error {
	return EnsureGitInfoExclude(workDir, codechoGitignoreLine, codawayExcludeLine)
}

// EnsureGitInfoExclude idempotently adds patterns to the repository's local
// info/exclude file (supporting both standard .git directories and git
// worktrees whose .git is a gitdir pointer file). Non-git directories are skipped.
func EnsureGitInfoExclude(workDir string, patterns ...string) error {
	if strings.TrimSpace(workDir) == "" {
		return fmt.Errorf("workspace: empty workDir for git exclude")
	}
	if len(patterns) == 0 {
		patterns = []string{codechoGitignoreLine, codawayExcludeLine}
	}
	gitDir, ok, err := resolveGitCommonDir(workDir)
	if err != nil || !ok {
		return err
	}
	infoDir := filepath.Join(gitDir, "info")
	if err := os.MkdirAll(infoDir, 0o755); err != nil {
		return fmt.Errorf("workspace: create git info dir: %w", err)
	}
	excludePath := filepath.Join(infoDir, "exclude")
	existingBytes, err := os.ReadFile(excludePath)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("workspace: read %s: %w", excludePath, err)
	}
	existing := string(existingBytes)

	var missing []string
	for _, pat := range patterns {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		if !excludeFileContainsPattern(existing, pat) {
			missing = append(missing, pat)
		}
	}
	if len(missing) == 0 {
		return nil
	}

	var b strings.Builder
	b.WriteString(existing)
	if len(existing) > 0 && !strings.HasSuffix(existing, "\n") {
		b.WriteByte('\n')
	}
	if !strings.Contains(existing, "# Codaway local state (auto-managed)") {
		if len(existing) > 0 && !strings.HasSuffix(existing, "\n\n") {
			b.WriteByte('\n')
		}
		b.WriteString("# Codaway local state (auto-managed)\n")
	}
	for _, pat := range missing {
		b.WriteString(pat)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(excludePath, []byte(b.String()), 0o644); err != nil {
		return fmt.Errorf("workspace: write %s: %w", excludePath, err)
	}
	return nil
}

func resolveGitCommonDir(workDir string) (string, bool, error) {
	dotGit := filepath.Join(workDir, ".git")
	info, err := os.Stat(dotGit)
	if os.IsNotExist(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("workspace: stat .git: %w", err)
	}
	if info.IsDir() {
		return dotGit, true, nil
	}
	// Git worktree or submodule: `.git` is a file containing `gitdir: <path>`.
	raw, err := os.ReadFile(dotGit)
	if err != nil {
		return "", false, fmt.Errorf("workspace: read .git file: %w", err)
	}
	var gitDir string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if after, ok := strings.CutPrefix(line, "gitdir:"); ok {
			gitDir = strings.TrimSpace(after)
			break
		}
	}
	if gitDir == "" {
		return "", false, nil
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Clean(filepath.Join(workDir, gitDir))
	}
	// In git worktrees, `info/exclude` is read from `commondir` (the main .git).
	if commonRaw, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
		commonPath := strings.TrimSpace(string(commonRaw))
		if commonPath != "" {
			if !filepath.IsAbs(commonPath) {
				commonPath = filepath.Clean(filepath.Join(gitDir, commonPath))
			}
			return commonPath, true, nil
		}
	}
	return gitDir, true, nil
}

func excludeFileContainsPattern(content, pattern string) bool {
	base := strings.TrimSuffix(pattern, "/")
	candidates := map[string]bool{
		base:               true,
		base + "/":         true,
		base + "/**":       true,
		"**/" + base:       true,
		"**/" + base + "/": true,
		pattern:            true,
	}
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		if candidates[line] || line == "*" || line == ".*" {
			return true
		}
	}
	return false
}
