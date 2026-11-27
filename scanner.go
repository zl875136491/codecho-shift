package shift

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// SubRepoProfile describes an independent nested Git repository discovered inside a project root.
type SubRepoProfile struct {
	Name          string `json:"name"`
	RelPath       string `json:"rel_path"`
	Path          string `json:"path,omitempty"`
	RemoteURL     string `json:"remote_url,omitempty"`
	DefaultBranch string `json:"default_branch,omitempty"`
	Stack         string `json:"stack,omitempty"`
	IgnoredInRoot bool   `json:"ignored_in_root,omitempty"`
}

// ModuleProfile summarizes one subproject or root module discovered in workDir.
type ModuleProfile struct {
	Name          string   `json:"name"`
	RelPath       string   `json:"rel_path"`
	Stack         string   `json:"stack"`
	CheckCommands []string `json:"check_commands,omitempty"`
}

// ProjectProfile captures automatically scanned engineering facts for cold-start context.
type ProjectProfile struct {
	GitRemoteURL       string           `json:"git_remote_url,omitempty"`
	DefaultBranch      string           `json:"default_branch,omitempty"`
	AutoGitInitialized bool             `json:"auto_git_initialized,omitempty"`
	Worktrees          []string         `json:"worktrees,omitempty"`
	SubRepos           []SubRepoProfile `json:"sub_repos,omitempty"`
	Modules            []ModuleProfile  `json:"modules,omitempty"`
	DocHints           []string         `json:"doc_hints,omitempty"`
	RepoGuidance       string           `json:"repo_guidance,omitempty"`
	ScannedAt          string           `json:"scanned_at"`
}

// ScanWorkspaceProfile inspects workDir (up to 2 nested levels for monorepos)
// to extract technology stacks, build/check commands, git metadata, nested git
// subprojects, and existing project instruction files so any downstream Agent
// immediately has key context.
func ScanWorkspaceProfile(ctx context.Context, workDir string) ProjectProfile {
	prof := ProjectProfile{
		ScannedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if strings.TrimSpace(workDir) == "" {
		return prof
	}

	prof.GitRemoteURL = gitTrimOutput(ctx, workDir, "remote", "get-url", "origin")
	prof.DefaultBranch = gitTrimOutput(ctx, workDir, "branch", "--show-current")
	prof.Worktrees = scanGitWorktrees(ctx, workDir)
	prof.SubRepos = DiscoverSubGitRepos(ctx, workDir)

	candidateDirs := collectScanDirs(workDir)
	for _, dir := range candidateDirs {
		if mod, ok := detectModule(workDir, dir); ok {
			prof.Modules = append(prof.Modules, mod)
		}
	}

	prof.DocHints, prof.RepoGuidance = extractRepoGuidance(workDir)
	return prof
}

// DiscoverSubGitRepos walks workDir to find nested subdirectories that maintain their own `.git`.
// Recursion stops inside each discovered nested repository so subrepo internals are not scanned redundantly.
func DiscoverSubGitRepos(ctx context.Context, rootDir string) []SubRepoProfile {
	canonRoot := CanonicalWorkDir(rootDir)
	if canonRoot == "" {
		return nil
	}
	info, err := os.Stat(canonRoot)
	if err != nil || !info.IsDir() {
		return nil
	}
	var subs []SubRepoProfile
	skipNames := map[string]bool{
		".git":         true,
		".codecho":     true,
		".codaway":     true,
		"node_modules": true,
		"vendor":       true,
		"dist":         true,
		"build":        true,
		"target":       true,
		"DerivedData":  true,
		".build":       true,
		"artifacts":    true,
	}
	_ = filepath.WalkDir(canonRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d == nil {
			return nil
		}
		if path == canonRoot {
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		name := d.Name()
		if skipNames[name] || strings.HasPrefix(name, ".") {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(canonRoot, path)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if strings.Count(relSlash, "/") >= 4 {
			return filepath.SkipDir
		}
		if _, gErr := os.Stat(filepath.Join(path, ".git")); gErr == nil {
			canonSub := CanonicalWorkDir(path)
			stack := ""
			if mod, ok := detectModule(canonRoot, path); ok {
				stack = mod.Stack
			}
			subs = append(subs, SubRepoProfile{
				Name:          filepath.Base(canonSub),
				RelPath:       relSlash,
				Path:          canonSub,
				RemoteURL:     gitTrimOutput(ctx, canonSub, "remote", "get-url", "origin"),
				DefaultBranch: gitTrimOutput(ctx, canonSub, "branch", "--show-current"),
				Stack:         stack,
			})
			return filepath.SkipDir
		}
		return nil
	})
	sort.Slice(subs, func(i, j int) bool { return subs[i].RelPath < subs[j].RelPath })
	return subs
}

func (p ProjectProfile) ToJSON() string {
	raw, err := json.Marshal(p)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

func ParseProjectProfile(raw string) ProjectProfile {
	var p ProjectProfile
	if strings.TrimSpace(raw) == "" {
		return p
	}
	_ = json.Unmarshal([]byte(raw), &p)
	return p
}

func gitTrimOutput(ctx context.Context, dir string, args ...string) string {
	gCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	fullArgs := append([]string{"-C", dir}, args...)
	out, err := exec.CommandContext(gCtx, "git", fullArgs...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func scanGitWorktrees(ctx context.Context, dir string) []string {
	out := gitTrimOutput(ctx, dir, "worktree", "list", "--porcelain")
	if out == "" {
		return nil
	}
	var wts []string
	for _, line := range strings.Split(out, "\n") {
		if after, ok := strings.CutPrefix(strings.TrimSpace(line), "worktree "); ok {
			wt := strings.TrimSpace(after)
			if wt != "" {
				wts = append(wts, wt)
			}
		}
	}
	if len(wts) > 8 {
		wts = wts[:8]
	}
	return wts
}

func collectScanDirs(root string) []string {
	seen := map[string]bool{}
	var dirs []string
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			dirs = append(dirs, p)
		}
	}
	add(root)

	entries, err := os.ReadDir(root)
	if err != nil {
		return dirs
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" || name == "dist" || name == "build" || name == "target" {
			continue
		}
		sub := filepath.Join(root, name)
		add(sub)
		// Support two-level monorepos such as `source_code/*`, `apps/*`, `packages/*`, `services/*`.
		subEntries, err := os.ReadDir(sub)
		if err != nil {
			continue
		}
		sort.Slice(subEntries, func(i, j int) bool { return subEntries[i].Name() < subEntries[j].Name() })
		for _, se := range subEntries {
			if !se.IsDir() {
				continue
			}
			sn := se.Name()
			if strings.HasPrefix(sn, ".") || sn == "node_modules" || sn == "vendor" || sn == "dist" || sn == "build" || sn == "target" {
				continue
			}
			add(filepath.Join(sub, sn))
		}
	}
	return dirs
}

func detectModule(workDir, dir string) (ModuleProfile, bool) {
	rel, err := filepath.Rel(workDir, dir)
	if err != nil || rel == "" {
		rel = "."
	}
	rel = filepath.ToSlash(rel)

	var stacks []string
	var checks []string
	modName := filepath.Base(dir)
	if rel == "." {
		modName = filepath.Base(workDir)
	}

	if hasFile(dir, "scripts", "check") {
		prefix := "./scripts/check"
		if rel != "." {
			prefix = "cd " + rel + " && ./scripts/check"
		}
		checks = append(checks, prefix)
	}

	if raw, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil {
		stacks = append(stacks, "Go")
		for _, l := range strings.Split(string(raw), "\n") {
			if after, ok := strings.CutPrefix(strings.TrimSpace(l), "module "); ok {
				modPath := strings.TrimSpace(after)
				if parts := strings.Split(modPath, "/"); len(parts) > 0 && parts[len(parts)-1] != "" {
					modName = parts[len(parts)-1]
				}
				break
			}
		}
		cmd := "go test ./..."
		if rel != "." {
			cmd = "cd " + rel + " && go test ./..."
		}
		checks = append(checks, cmd)
	}

	if hasFile(dir, "Package.swift") || hasGlob(dir, "*.xcodeproj") {
		stacks = append(stacks, "Swift/iOS")
		if hasFile(dir, "Package.swift") {
			cmd := "swift test"
			if rel != "." {
				cmd = "cd " + rel + " && swift test"
			}
			checks = append(checks, cmd)
		}
	}

	if raw, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		var pkg struct {
			Name    string            `json:"name"`
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal(raw, &pkg) == nil {
			stacks = append(stacks, "Node/TS")
			if strings.TrimSpace(pkg.Name) != "" {
				modName = pkg.Name
			}
			for _, scriptName := range []string{"check", "test", "build"} {
				if _, ok := pkg.Scripts[scriptName]; ok {
					cmd := "npm run " + scriptName
					if rel != "." {
						cmd = "cd " + rel + " && npm run " + scriptName
					}
					checks = append(checks, cmd)
				}
			}
		}
	}

	if hasFile(dir, "Cargo.toml") {
		stacks = append(stacks, "Rust")
		cmd := "cargo test"
		if rel != "." {
			cmd = "cd " + rel + " && cargo test"
		}
		checks = append(checks, cmd)
	}

	if hasFile(dir, "pyproject.toml") || hasFile(dir, "requirements.txt") {
		stacks = append(stacks, "Python")
		cmd := "pytest"
		if rel != "." {
			cmd = "cd " + rel + " && pytest"
		}
		checks = append(checks, cmd)
	}

	if len(stacks) == 0 && rel != "." {
		return ModuleProfile{}, false
	}
	if len(stacks) == 0 && len(checks) == 0 {
		return ModuleProfile{}, false
	}
	return ModuleProfile{
		Name:          modName,
		RelPath:       rel,
		Stack:         strings.Join(stacks, "+"),
		CheckCommands: dedupeStrings(checks),
	}, true
}

func extractRepoGuidance(workDir string) ([]string, string) {
	candidates := []string{"AGENTS.md", "CLAUDE.md", ".cursorrules", "README.md"}
	var found []string
	var parts []string
	totalBudget := 900

	for _, rel := range candidates {
		full := filepath.Join(workDir, rel)
		raw, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		found = append(found, rel)
		if totalBudget <= 0 || len(parts) >= 2 {
			continue
		}
		snippet := compactDocText(string(raw), minInt(450, totalBudget))
		if snippet != "" {
			parts = append(parts, fmtDocSnippet(rel, snippet))
			totalBudget -= len([]rune(snippet))
		}
	}
	return found, strings.Join(parts, "\n")
}

func fmtDocSnippet(rel, body string) string {
	return "[" + rel + "] " + body
}

func compactDocText(src string, maxRunes int) string {
	lines := strings.Split(src, "\n")
	var kept []string
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "```") || strings.HasPrefix(trim, "<!--") {
			continue
		}
		kept = append(kept, trim)
		if len(strings.Join(kept, " ")) >= maxRunes {
			break
		}
	}
	joined := strings.Join(kept, " | ")
	runes := []rune(joined)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes-3]) + "..."
	}
	return joined
}

func hasFile(dir string, elems ...string) bool {
	parts := append([]string{dir}, elems...)
	st, err := os.Stat(filepath.Join(parts...))
	return err == nil && !st.IsDir()
}

func hasGlob(dir, pattern string) bool {
	matches, err := filepath.Glob(filepath.Join(dir, pattern))
	return err == nil && len(matches) > 0
}

func dedupeStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
