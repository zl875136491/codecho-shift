package shift

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/zl875136491/codecho-shift/gitstate"
	"github.com/zl875136491/codecho-shift/store"
)

// Engine coordinates Shift project binding, scanning, context synthesis, and
// cross-agent session handoff over store.Store.
type Engine struct {
	store    *store.Store
	sessions SessionReader
}

// New creates a Shift Engine backed by st.
func New(st *store.Store, sessions SessionReader) *Engine {
	return &Engine{store: st, sessions: sessions}
}

// HandoffSnapshot holds structured cross-driver state for seamless task relay.
type HandoffSnapshot struct {
	ProjectShiftID string                   `json:"project_shift_id"`
	ProjectName    string                   `json:"project_name"`
	ActiveEnv      string                   `json:"active_env"`
	SessionID      string                   `json:"session_id"`
	FromDriver     string                   `json:"from_driver,omitempty"`
	ToDriver       string                   `json:"to_driver,omitempty"`
	Objective      string                   `json:"objective,omitempty"`
	Decisions      []store.ShiftDecision    `json:"decisions,omitempty"`
	Rules          []store.ShiftRule        `json:"rules,omitempty"`
	TaskNodes      []store.ShiftTaskNode    `json:"task_nodes,omitempty"`
	TouchedFiles   []store.ShiftTouchedFile `json:"touched_files,omitempty"`
	RecentMessages []string                 `json:"recent_messages,omitempty"`
	GeneratedAt    string                   `json:"generated_at"`
}

// CanonicalWorkDir resolves symlinks (falling back to Abs) so bindings match reliably.
func CanonicalWorkDir(workDir string) string {
	trimmed := strings.TrimSpace(workDir)
	if trimmed == "" {
		return ""
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return filepath.Clean(trimmed)
	}
	if eval, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(eval)
	}
	return filepath.Clean(abs)
}

// VerifyOrRequireBinding implements the strict Shift binding state machine:
// 1. Check `<workDir>/.codaway/shift_info.yaml` and verify `project_shift_id` exists in SQLite.
// 2. If missing/unrecognized locally, reverse-lookup `shift_bindings` by canonical `work_dir` and heal anchor.
// 3. If still unbound, return a `BindingRequired` payload so the caller can pause session creation.
func (e *Engine) VerifyOrRequireBinding(ctx context.Context, workDir string) (*store.ShiftProject, *store.ShiftBinding, *BindingRequired, error) {
	if e == nil || e.store == nil {
		return nil, nil, nil, errors.New("shift: store unavailable")
	}
	canon := CanonicalWorkDir(workDir)
	if canon == "" {
		return nil, nil, nil, errors.New("shift: empty work_dir")
	}

	reason := "NO_SHIFT_ID_FOUND"
	anchor, hasAnchor, anchorErr := ReadAnchor(canon)
	if hasAnchor && anchorErr == nil {
		proj, found, err := e.store.GetShiftProject(ctx, anchor.ProjectShiftID)
		if err != nil {
			return nil, nil, nil, err
		}
		if found {
			binding, err := e.store.BindWorkDirToProject(ctx, proj.ProjectShiftID, canon)
			if err != nil {
				return nil, nil, nil, err
			}
			_ = WriteAnchor(canon, Anchor{
				Version:        2,
				ProjectShiftID: proj.ProjectShiftID,
				ProjectName:    proj.Name,
				BoundAt:        anchor.BoundAt,
			})
			return &proj, &binding, nil, nil
		}
		reason = "ANCHOR_PROJECT_NOT_IN_LOCAL_DB"
	} else if anchorErr != nil {
		reason = "INVALID_SHIFT_ANCHOR"
	}

	// Fallback: reverse-lookup by canonical path in project_repos / shift_bindings.
	if existingRepo, foundRepo, err := e.store.GetProjectRepoByPath(ctx, canon); err != nil {
		return nil, nil, nil, err
	} else if foundRepo {
		proj, foundProj, err := e.store.GetShiftProject(ctx, existingRepo.ProjectShiftID)
		if err != nil {
			return nil, nil, nil, err
		}
		if foundProj {
			updatedBind, err := e.store.BindWorkDirToProject(ctx, proj.ProjectShiftID, canon)
			if err != nil {
				return nil, nil, nil, err
			}
			_ = WriteAnchor(canon, Anchor{
				Version:        2,
				ProjectShiftID: proj.ProjectShiftID,
				ProjectName:    proj.Name,
			})
			return &proj, &updatedBind, nil, nil
		}
	}

	if existingBind, foundBind, err := e.store.GetShiftBindingByWorkDir(ctx, canon); err != nil {
		return nil, nil, nil, err
	} else if foundBind {
		proj, foundProj, err := e.store.GetShiftProject(ctx, existingBind.ProjectShiftID)
		if err != nil {
			return nil, nil, nil, err
		}
		if foundProj {
			updatedBind, err := e.store.BindWorkDirToProject(ctx, proj.ProjectShiftID, canon)
			if err != nil {
				return nil, nil, nil, err
			}
			_ = WriteAnchor(canon, Anchor{
				Version:        2,
				ProjectShiftID: proj.ProjectShiftID,
				ProjectName:    proj.Name,
			})
			return &proj, &updatedBind, nil, nil
		}
	}

	// Still unbound -> assemble strict interception payload with existing projects.
	projects, err := e.store.ListShiftProjects(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	existing := make([]ProjectSummary, 0, len(projects))
	for _, p := range projects {
		repos, _ := e.store.ListProjectRepos(ctx, p.ProjectShiftID)
		dirs := make([]string, 0, len(repos))
		for _, r := range repos {
			dirs = append(dirs, r.Path)
		}
		if len(dirs) == 0 {
			bindings, _ := e.store.ListShiftBindingsByProject(ctx, p.ProjectShiftID)
			for _, b := range bindings {
				dirs = append(dirs, b.WorkDir)
			}
		}
		existing = append(existing, ProjectSummary{
			ProjectShiftID: p.ProjectShiftID,
			ProjectName:    p.Name,
			BoundDirs:      dirs,
		})
	}

	suggested := filepath.Base(canon)
	if suggested == "" || suggested == "." || suggested == "/" {
		suggested = "workspace-project"
	}
	req := &BindingRequired{
		RequestID:        fmt.Sprintf("req_bind_%d", time.Now().UnixMilli()),
		WorkDir:          canon,
		SuggestedName:    suggested,
		Reason:           reason,
		ExistingProjects: existing,
	}
	return nil, nil, req, nil
}

// InitProject scans workDir (when provided), validates global name uniqueness,
// creates the Shift project, binds workDir as its primary ProjectRepo, and
// writes `<workDir>/.codaway/shift_info.yaml`.
func (e *Engine) InitProject(ctx context.Context, workDir, projectName, _ string) (store.ShiftProject, error) {
	if e == nil || e.store == nil {
		return store.ShiftProject{}, errors.New("shift: store unavailable")
	}
	canon := CanonicalWorkDir(workDir)
	name := strings.TrimSpace(projectName)
	if name == "" && canon != "" {
		if existingRepo, ok, rErr := e.store.GetProjectRepoByPath(ctx, canon); rErr == nil && ok {
			if existingProj, foundProj, pErr := e.store.GetShiftProject(ctx, existingRepo.ProjectShiftID); pErr == nil && foundProj {
				_ = WriteAnchor(canon, Anchor{
					Version:        2,
					ProjectShiftID: existingProj.ProjectShiftID,
					ProjectName:    existingProj.Name,
				})
				return existingProj, nil
			}
		}
		name = filepath.Base(canon)
	}
	if name == "" {
		return store.ShiftProject{}, errors.New("shift: project_name or work_dir is required")
	}

	var profile ProjectProfile
	var autoGitInit bool
	if canon != "" {
		if info, statErr := os.Stat(canon); statErr == nil && info.IsDir() {
			autoGitInit = ensureLocalGitIfMissing(ctx, canon)
		}
		profile = ScanWorkspaceProfile(ctx, canon)
		profile.AutoGitInitialized = autoGitInit
	}
	proj, err := e.store.CreateShiftProject(ctx, store.ShiftProject{
		Name:         name,
		GitRemoteURL: profile.GitRemoteURL,
		ProfileJSON:  profile.ToJSON(),
	})
	if err != nil {
		return store.ShiftProject{}, err
	}

	if canon != "" {
		if _, err := e.store.BindWorkDirToProject(ctx, proj.ProjectShiftID, canon); err != nil {
			return store.ShiftProject{}, err
		}
		if err := WriteAnchor(canon, Anchor{
			Version:        2,
			ProjectShiftID: proj.ProjectShiftID,
			ProjectName:    proj.Name,
		}); err != nil {
			return store.ShiftProject{}, err
		}
		if updatedProf, updatedProj, sErr := e.syncSubReposAndLocalIgnores(ctx, proj, canon, profile); sErr == nil {
			profile = updatedProf
			proj = updatedProj
		}
	}
	return proj, nil
}

// BindExistingProject binds workDir to an existing Shift project (by ID or name).
func (e *Engine) BindExistingProject(ctx context.Context, workDir, idOrName string) (store.ShiftProject, error) {
	if e == nil || e.store == nil {
		return store.ShiftProject{}, errors.New("shift: store unavailable")
	}
	canon := CanonicalWorkDir(workDir)
	if canon == "" {
		return store.ShiftProject{}, errors.New("shift: work_dir is required")
	}
	proj, found, err := e.LookupProject(ctx, idOrName)
	if err != nil {
		return store.ShiftProject{}, err
	}
	if !found {
		return store.ShiftProject{}, fmt.Errorf("shift: project %q not found", idOrName)
	}

	// Enrich profile if the newly bound dir reveals additional modules/branches.
	if strings.TrimSpace(proj.ProfileJSON) == "" || strings.TrimSpace(proj.ProfileJSON) == "{}" {
		prof := ScanWorkspaceProfile(ctx, canon)
		_ = e.store.UpdateShiftProjectProfile(ctx, proj.ProjectShiftID, prof.GitRemoteURL, prof.ToJSON(), "")
		proj.ProfileJSON = prof.ToJSON()
	}

	if _, err := e.store.BindWorkDirToProject(ctx, proj.ProjectShiftID, canon); err != nil {
		return store.ShiftProject{}, err
	}
	if err := WriteAnchor(canon, Anchor{
		Version:        2,
		ProjectShiftID: proj.ProjectShiftID,
		ProjectName:    proj.Name,
	}); err != nil {
		return store.ShiftProject{}, err
	}
	return proj, nil
}

// AddRepoToProject associates an additional repository directory with a Shift Project.
func (e *Engine) AddRepoToProject(ctx context.Context, projectShiftID, repoPath, name, role string, isPrimary bool) (store.ProjectRepo, error) {
	if e == nil || e.store == nil {
		return store.ProjectRepo{}, errors.New("shift: store unavailable")
	}
	canon := CanonicalWorkDir(repoPath)
	if canon == "" {
		return store.ProjectRepo{}, errors.New("shift: repo path is required")
	}
	proj, found, err := e.LookupProject(ctx, projectShiftID)
	if err != nil {
		return store.ProjectRepo{}, err
	}
	if !found {
		return store.ProjectRepo{}, fmt.Errorf("shift: project %q not found", projectShiftID)
	}
	repo, err := e.store.AddProjectRepo(ctx, store.ProjectRepo{
		ProjectShiftID: proj.ProjectShiftID,
		Path:           canon,
		Name:           name,
		Role:           role,
		IsPrimary:      isPrimary,
	})
	if err != nil {
		return store.ProjectRepo{}, err
	}
	if info, statErr := os.Stat(canon); statErr == nil && info.IsDir() {
		autoGitInit := false
		if repo.IsPrimary {
			autoGitInit = ensureLocalGitIfMissing(ctx, canon)
		}
		_ = WriteAnchor(canon, Anchor{
			Version:        2,
			ProjectShiftID: proj.ProjectShiftID,
			ProjectName:    proj.Name,
		})
		if repo.IsPrimary || strings.TrimSpace(proj.ProfileJSON) == "" || strings.TrimSpace(proj.ProfileJSON) == "{}" {
			prof := ScanWorkspaceProfile(ctx, canon)
			prof.AutoGitInitialized = autoGitInit
			if _, _, _ = e.syncSubReposAndLocalIgnores(ctx, proj, canon, prof); true {
				// profile & subrepos persisted inside syncSubReposAndLocalIgnores
			}
		}
	}
	return repo, nil
}

// RemoveRepoFromProject unlinks a repository from a Shift Project and cleans its local anchor.
func (e *Engine) RemoveRepoFromProject(ctx context.Context, projectShiftID, repoID string) error {
	if e == nil || e.store == nil {
		return errors.New("shift: store unavailable")
	}
	repo, ok, err := e.store.GetProjectRepo(ctx, repoID)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	if err := e.store.RemoveProjectRepo(ctx, projectShiftID, repoID); err != nil {
		return err
	}
	if repo.Path != "" {
		_ = RemoveAnchor(repo.Path)
	}
	return nil
}

// SetPrimaryRepo promotes repoID as the primary repository of projectShiftID.
func (e *Engine) SetPrimaryRepo(ctx context.Context, projectShiftID, repoID string) error {
	if e == nil || e.store == nil {
		return errors.New("shift: store unavailable")
	}
	return e.store.SetPrimaryProjectRepo(ctx, projectShiftID, repoID)
}

// RefreshProfile rescans workDir and updates the bound Shift project's profile.
func (e *Engine) RefreshProfile(ctx context.Context, workDir string) (store.ShiftProject, ProjectProfile, error) {
	proj, _, found, err := e.ResolveBoundProject(ctx, workDir)
	if err != nil {
		return store.ShiftProject{}, ProjectProfile{}, err
	}
	if !found {
		return store.ShiftProject{}, ProjectProfile{}, fmt.Errorf("shift: %s is not bound to a Shift project", workDir)
	}
	canon := CanonicalWorkDir(workDir)
	existingProf := ParseProjectProfile(proj.ProfileJSON)
	autoGitInit := ensureLocalGitIfMissing(ctx, canon) || existingProf.AutoGitInitialized
	prof := ScanWorkspaceProfile(ctx, canon)
	prof.AutoGitInitialized = autoGitInit
	updatedProf, updatedProj, err := e.syncSubReposAndLocalIgnores(ctx, proj, canon, prof)
	if err != nil {
		return store.ShiftProject{}, ProjectProfile{}, err
	}
	return updatedProj, updatedProf, nil
}

func ensureLocalGitIfMissing(ctx context.Context, dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	if _, gErr := os.Stat(filepath.Join(dir, ".git")); gErr == nil {
		_ = gitstate.EnsureCodechoGitignore(dir)
		return false
	}
	gCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := exec.CommandContext(gCtx, "git", "init", dir).Run(); err != nil {
		return false
	}
	_ = gitstate.EnsureCodechoGitignore(dir)
	return true
}

func (e *Engine) syncSubReposAndLocalIgnores(
	ctx context.Context,
	proj store.ShiftProject,
	rootDir string,
	prof ProjectProfile,
) (ProjectProfile, store.ShiftProject, error) {
	subs := DiscoverSubGitRepos(ctx, rootDir)
	if len(subs) > 0 {
		excludePatterns := make([]string, 0, len(subs)+2)
		excludePatterns = append(excludePatterns, ".codecho/", ".codaway/")
		for i := range subs {
			pat := strings.TrimSuffix(subs[i].RelPath, "/") + "/"
			excludePatterns = append(excludePatterns, pat)
			subs[i].IgnoredInRoot = true
		}
		_ = gitstate.EnsureGitInfoExclude(rootDir, excludePatterns...)
	} else {
		_ = gitstate.EnsureCodechoGitignore(rootDir)
	}

	prof.SubRepos = subs
	for _, sub := range subs {
		if sub.Path == "" {
			continue
		}
		_ = gitstate.EnsureCodechoGitignore(sub.Path)
		// Skip reassigning if this path is already bound to a different project.
		if existing, ok, err := e.store.GetProjectRepoByPath(ctx, sub.Path); err == nil && ok && existing.ProjectShiftID != proj.ProjectShiftID {
			continue
		}
		role := "subproject"
		if sub.Stack != "" {
			role = "subproject (" + sub.Stack + ")"
		}
		displayName := sub.RelPath
		if displayName == "" {
			displayName = sub.Name
		}
		_, _ = e.store.AddProjectRepo(ctx, store.ProjectRepo{
			ProjectShiftID: proj.ProjectShiftID,
			Path:           sub.Path,
			Name:           displayName,
			Role:           role,
			IsPrimary:      false,
		})
	}

	profJSON := prof.ToJSON()
	if err := e.store.UpdateShiftProjectProfile(ctx, proj.ProjectShiftID, prof.GitRemoteURL, profJSON, ""); err != nil {
		return prof, proj, err
	}
	proj.ProfileJSON = profJSON
	if prof.GitRemoteURL != "" {
		proj.GitRemoteURL = prof.GitRemoteURL
	}

	autoDesc := formatAutoProjectSummary(prof)
	if strings.TrimSpace(proj.Description) == "" && autoDesc != "" {
		_ = e.store.UpdateShiftProject(ctx, proj.ProjectShiftID, "", autoDesc, "", profJSON)
		proj.Description = autoDesc
	}
	return prof, proj, nil
}

func formatAutoProjectSummary(prof ProjectProfile) string {
	var parts []string
	if prof.AutoGitInitialized {
		parts = append(parts, "已自动初始化根仓库本地 Git")
	}
	if len(prof.SubRepos) > 0 {
		names := make([]string, 0, len(prof.SubRepos))
		for _, s := range prof.SubRepos {
			names = append(names, s.RelPath)
		}
		parts = append(parts, fmt.Sprintf("检测到 %d 个独立 Git 子项目 (%s)，已在根仓库 .git/info/exclude 中本地忽略", len(prof.SubRepos), strings.Join(names, ", ")))
	}
	return strings.Join(parts, "；")
}

// UnbindWorkDir removes workDir's binding and local `.codaway/shift_info.yaml`.
func (e *Engine) UnbindWorkDir(ctx context.Context, workDir string) error {
	canon := CanonicalWorkDir(workDir)
	if e != nil && e.store != nil && canon != "" {
		_ = e.store.UnbindWorkDir(ctx, canon)
	}
	return RemoveAnchor(canon)
}

// LookupProject resolves a ShiftProject by ID first, then case-insensitive name.
func (e *Engine) LookupProject(ctx context.Context, idOrName string) (store.ShiftProject, bool, error) {
	q := strings.TrimSpace(idOrName)
	if q == "" {
		return store.ShiftProject{}, false, nil
	}
	if p, ok, err := e.store.GetShiftProject(ctx, q); err != nil || ok {
		return p, ok, err
	}
	return e.store.GetShiftProjectByName(ctx, q)
}

// ResolveBoundProject looks up the bound ShiftProject and associated ProjectRepo
// without triggering interactive interception, walking ancestor directories so
// nested subdirectories of a bound repository inherit its Shift project automatically.
func (e *Engine) ResolveBoundProject(ctx context.Context, workDir string) (store.ShiftProject, store.ProjectRepo, bool, error) {
	if e == nil || e.store == nil || strings.TrimSpace(workDir) == "" {
		return store.ShiftProject{}, store.ProjectRepo{}, false, nil
	}
	curr := CanonicalWorkDir(workDir)
	var proj store.ShiftProject
	var repo store.ProjectRepo
	var found bool

	for curr != "" {
		if r, ok, err := e.store.GetProjectRepoByPath(ctx, curr); err != nil {
			return store.ShiftProject{}, store.ProjectRepo{}, false, err
		} else if ok {
			proj, found, err = e.store.GetShiftProject(ctx, r.ProjectShiftID)
			if err != nil {
				return store.ShiftProject{}, store.ProjectRepo{}, false, err
			}
			if found {
				repo = r
				break
			}
		}
		if anchor, ok, err := ReadAnchor(curr); err == nil && ok {
			proj, found, err = e.store.GetShiftProject(ctx, anchor.ProjectShiftID)
			if err != nil {
				return store.ShiftProject{}, store.ProjectRepo{}, false, err
			}
			if found {
				if r, hasR, _ := e.store.GetProjectRepoByPath(ctx, curr); hasR {
					repo = r
				} else {
					repo = store.ProjectRepo{ProjectShiftID: proj.ProjectShiftID, Path: curr, Name: filepath.Base(curr)}
				}
				break
			}
		}
		if b, ok, err := e.store.GetShiftBindingByWorkDir(ctx, curr); err != nil {
			return store.ShiftProject{}, store.ProjectRepo{}, false, err
		} else if ok {
			proj, found, err = e.store.GetShiftProject(ctx, b.ProjectShiftID)
			if err != nil {
				return store.ShiftProject{}, store.ProjectRepo{}, false, err
			}
			if found {
				if r, hasR, _ := e.store.GetProjectRepoByPath(ctx, curr); hasR {
					repo = r
				} else {
					repo = store.ProjectRepo{ProjectShiftID: proj.ProjectShiftID, Path: curr, Name: filepath.Base(curr)}
				}
				break
			}
		}
		parent := filepath.Dir(curr)
		if parent == curr {
			break
		}
		curr = parent
	}
	if !found {
		return store.ShiftProject{}, store.ProjectRepo{}, false, nil
	}
	return proj, repo, true, nil
}

// SyncGitTouchedFiles inspects git status in workDir and persists changed paths
// into `shift_touched_files` so subsequent Agents immediately see what changed.
func (e *Engine) SyncGitTouchedFiles(ctx context.Context, projectID, sessionID, workDir string) {
	if e == nil || e.store == nil || strings.TrimSpace(projectID) == "" || strings.TrimSpace(workDir) == "" {
		return
	}
	gCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(gCtx, "git", "-C", workDir, "status", "--porcelain=v1").Output()
	if err != nil {
		return
	}
	now := time.Now()
	lines := strings.Split(string(out), "\n")
	count := 0
	for _, line := range lines {
		line = strings.TrimRight(line, "\r")
		if len(line) < 4 {
			continue
		}
		code := strings.TrimSpace(line[:2])
		filePath := strings.TrimSpace(line[3:])
		if strings.Contains(filePath, " -> ") {
			parts := strings.Split(filePath, " -> ")
			filePath = parts[len(parts)-1]
		}
		filePath = strings.Trim(filePath, `"`)
		if filePath == "" {
			continue
		}
		changeType := "MODIFIED"
		switch {
		case strings.Contains(code, "?"):
			changeType = "UNTRACKED"
		case strings.Contains(code, "A"):
			changeType = "ADDED"
		case strings.Contains(code, "D"):
			changeType = "DELETED"
		}
		sum := sha256.Sum256([]byte(changeType + ":" + filePath))
		_ = e.store.UpsertShiftTouchedFile(ctx, store.ShiftTouchedFile{
			ProjectShiftID: projectID,
			SessionID:      sessionID,
			FilePath:       filePath,
			ChangeType:     changeType,
			GitDiffHash:    hex.EncodeToString(sum[:6]),
			UpdatedAt:      now,
		})
		count++
		if count >= 40 {
			break
		}
	}
}

// BuildProjectContextBrief renders a dense, structured prompt projection of all
// critical Shift knowledge for the project bound to workDir (all associated
// repositories, rules, decisions, servers, masked credential metadata, pipelines,
// recent agent attribution work logs, task steps, and touched files).
func (e *Engine) BuildProjectContextBrief(ctx context.Context, workDir, sessionID, tagFilter, handoffBrief string) string {
	proj, currentRepo, bound, err := e.ResolveBoundProject(ctx, workDir)
	if err != nil || !bound {
		return strings.TrimSpace(handoffBrief)
	}
	tagFilter = strings.TrimSpace(tagFilter)

	prof := ParseProjectProfile(proj.ProfileJSON)
	repos, _ := e.store.ListProjectRepos(ctx, proj.ProjectShiftID)
	rules, _ := e.store.ListShiftRules(ctx, proj.ProjectShiftID, tagFilter, true)
	decisions, _ := e.store.ListShiftDecisions(ctx, proj.ProjectShiftID, true)
	servers, _ := e.store.ListShiftServers(ctx, proj.ProjectShiftID, tagFilter)
	creds, _ := e.store.ListShiftCredentialsMeta(ctx, proj.ProjectShiftID, tagFilter)
	pipelines, _ := e.store.ListShiftPipelines(ctx, proj.ProjectShiftID, tagFilter)
	nodes, _ := e.store.ListShiftTaskNodes(ctx, proj.ProjectShiftID, sessionID, 12)
	touched, _ := e.store.ListShiftTouchedFiles(ctx, proj.ProjectShiftID, "", 15)
	workLogs, _ := e.store.ListShiftWorkLogs(ctx, proj.ProjectShiftID, "", 8)

	var b strings.Builder
	b.WriteString("<CodawayShiftContext>\n")
	fmt.Fprintf(&b, "Project: %s (ID: %s)\n", proj.Name, proj.ProjectShiftID)
	if proj.Description != "" {
		fmt.Fprintf(&b, "Description: %s\n", proj.Description)
	}
	if currentRepo.Path != "" {
		fmt.Fprintf(&b, "Current Working Repo: %s (%s)\n", currentRepo.Name, currentRepo.Path)
	}
	if prof.DefaultBranch != "" || proj.GitRemoteURL != "" || prof.AutoGitInitialized {
		fmt.Fprintf(&b, "Git: branch=%s remote=%s auto_initialized=%v\n", fallbackDash(prof.DefaultBranch), fallbackDash(proj.GitRemoteURL), prof.AutoGitInitialized)
	}
	if len(prof.SubRepos) > 0 {
		b.WriteString("Nested Sub-Repositories (ignored in root .git/info/exclude to avoid git overlap):\n")
		for _, sub := range prof.SubRepos {
			fmt.Fprintf(&b, "  - %s (rel=%s, stack=%s, remote=%s, ignored_in_root=%v)\n",
				sub.Name, sub.RelPath, fallbackDash(sub.Stack), fallbackDash(sub.RemoteURL), sub.IgnoredInRoot)
		}
	}
	if len(repos) > 0 {
		b.WriteString("Associated Git Repositories:\n")
		for _, r := range repos {
			marker := ""
			if r.IsPrimary {
				marker = " [PRIMARY]"
			}
			roleNote := ""
			if r.Role != "" {
				roleNote = " (" + r.Role + ")"
			}
			fmt.Fprintf(&b, "  - %s%s%s: %s\n", r.Name, marker, roleNote, r.Path)
		}
	}

	if len(prof.Modules) > 0 {
		b.WriteString("Modules & Verification Commands:\n")
		for i, m := range prof.Modules {
			if i >= 12 {
				break
			}
			line := fmt.Sprintf("  - %s (%s) [%s]", m.RelPath, m.Stack, m.Name)
			if len(m.CheckCommands) > 0 {
				line += " -> check: `" + strings.Join(m.CheckCommands, "`; `") + "`"
			}
			b.WriteString(line + "\n")
		}
	}
	if prof.RepoGuidance != "" {
		fmt.Fprintf(&b, "Repo Conventions (%s): %s\n", strings.Join(prof.DocHints, ", "), prof.RepoGuidance)
	}

	if len(rules) > 0 {
		b.WriteString("Active Project Rules (MUST OBEY):\n")
		for _, r := range rules {
			tagNote := ""
			if r.Tag != "" {
				tagNote = "/tag:" + r.Tag
			}
			if r.Enforcement == "STRICT_BLOCK" {
				fmt.Fprintf(&b, "  - [STRICT_BLOCK/%s%s] %s", r.Category, tagNote, r.RuleText)
				if r.TriggerPattern != "" {
					fmt.Fprintf(&b, " (pattern: `%s`)", r.TriggerPattern)
				}
				b.WriteByte('\n')
			} else {
				fmt.Fprintf(&b, "  - [%s/%s%s] %s\n", r.Enforcement, r.Category, tagNote, r.RuleText)
			}
		}
	}

	if len(decisions) > 0 {
		b.WriteString("Active Architecture Decisions:\n")
		for i, d := range decisions {
			if i >= 10 {
				break
			}
			fmt.Fprintf(&b, "  - %s: %s", d.Topic, d.Choice)
			if d.Rationale != "" {
				fmt.Fprintf(&b, " (%s)", d.Rationale)
			}
			b.WriteByte('\n')
		}
	}

	if len(servers) > 0 || len(creds) > 0 || len(pipelines) > 0 {
		b.WriteString("Infrastructure Metadata (use shift_run_with_env / shift_run_pipeline; never inspect raw secrets):\n")
		for _, s := range servers {
			tagNote := ""
			if s.Tag != "" {
				tagNote = " tag=" + s.Tag
			}
			approvalNote := ""
			if s.RequiresApproval {
				approvalNote = " [REQUIRES_APPROVAL]"
			}
			fmt.Fprintf(&b, "  - Server %s [%s]%s%s: %s@%s:%d deploy=%s service=%s",
				s.Name, s.Role, tagNote, approvalNote, fallbackDash(s.SSHUser), s.Host, s.Port, fallbackDash(s.DeployPath), fallbackDash(s.ServiceName))
			if s.SSHAlias != "" {
				fmt.Fprintf(&b, " ssh_alias=%s", s.SSHAlias)
			}
			b.WriteByte('\n')
		}
		if len(creds) > 0 {
			keys := make([]string, 0, len(creds))
			for _, c := range creds {
				label := c.KeyName
				if c.Tag != "" {
					label += "[" + c.Tag + "]"
				}
				if c.MaskedPreview != "" {
					keys = append(keys, fmt.Sprintf("%s(%s, preview:%s)", label, c.ExposePolicy, c.MaskedPreview))
				} else {
					keys = append(keys, fmt.Sprintf("%s(%s)", label, c.ExposePolicy))
				}
			}
			fmt.Fprintf(&b, "  - Available Encrypted Credentials (masked only): %s\n", strings.Join(keys, ", "))
		}
		if len(pipelines) > 0 {
			names := make([]string, 0, len(pipelines))
			for _, p := range pipelines {
				label := p.Name
				if p.Tag != "" {
					label += "[" + p.Tag + "]"
				}
				names = append(names, label)
			}
			fmt.Fprintf(&b, "  - Available Pipelines: %s\n", strings.Join(names, ", "))
		}
	}

	if len(workLogs) > 0 {
		b.WriteString("Recent Agent Work Attribution Logs:\n")
		for _, wl := range workLogs {
			repoPart := ""
			if wl.RepoName != "" {
				repoPart = " @" + wl.RepoName
			}
			fmt.Fprintf(&b, "  - [%s/%s%s] %s\n", wl.Driver, wl.EventType, repoPart, wl.Summary)
		}
	}

	if len(nodes) > 0 {
		b.WriteString("Task Step Progress:\n")
		for _, n := range nodes {
			fmt.Fprintf(&b, "  - [%s] %s (%s)", n.Status, n.Title, fallbackDash(n.DriverUsed))
			if n.Summary != "" {
				fmt.Fprintf(&b, ": %s", n.Summary)
			}
			b.WriteByte('\n')
		}
	}

	if len(touched) > 0 {
		b.WriteString("Recently Touched Files Across Project:\n")
		for _, tf := range touched {
			fmt.Fprintf(&b, "  - [%s] %s\n", tf.ChangeType, tf.FilePath)
		}
	}

	if strings.TrimSpace(handoffBrief) != "" {
		b.WriteString("Cross-Agent Handoff Brief:\n")
		b.WriteString(strings.TrimSpace(handoffBrief))
		b.WriteByte('\n')
	}

	b.WriteString("Shift MCP Tools Available: shift_get_context, shift_get_infra, shift_upsert_infra, shift_add_rule, shift_record_decision, shift_upsert_step, shift_get_pipeline, shift_run_pipeline, shift_run_with_env, shift_handoff_export, shift_refresh_profile.\n")
	b.WriteString("请将用户口头提出的新规约立即用 shift_add_rule 固化，重要架构拍板用 shift_record_decision 记录，服务器/秘钥操作优先通过 shift_get_infra / shift_run_with_env / shift_run_pipeline 完成。\n")
	b.WriteString("</CodawayShiftContext>")
	return b.String()
}

// LatestSessionID returns the most recent host session for a project, if available.
func (e *Engine) LatestSessionID(ctx context.Context, projectID string) string {
	if e == nil || e.sessions == nil {
		return ""
	}
	id, err := e.sessions.ShiftLatestSessionID(ctx, projectID)
	if err != nil {
		return ""
	}
	return id
}

// BuildHandoffSnapshot collects session history, project decisions, rules, task
// progress, and git touched files to hand a running or completed task to another driver.
func (e *Engine) BuildHandoffSnapshot(ctx context.Context, sessionID string, fromDriver, toDriver string) (HandoffSnapshot, string, error) {
	if e == nil || e.store == nil {
		return HandoffSnapshot{}, "", errors.New("shift: store unavailable")
	}
	if e.sessions == nil {
		return HandoffSnapshot{}, "", errors.New("shift: session history unavailable")
	}
	sess, ok, err := e.sessions.ShiftSession(ctx, sessionID)
	if err != nil {
		return HandoffSnapshot{}, "", err
	}
	if !ok {
		return HandoffSnapshot{}, "", fmt.Errorf("shift: session %s not found", sessionID)
	}

	projectID := sess.ProjectShiftID
	var proj store.ShiftProject
	if projectID != "" {
		proj, _, _ = e.store.GetShiftProject(ctx, projectID)
	}

	var workDir string
	repoKey := sess.DefaultRepoID
	if repoKey == "" {
		repoKey = sess.WorkspaceID
	}
	if repoKey != "" {
		if r, foundR, _ := e.store.GetProjectRepo(ctx, repoKey); foundR {
			workDir = r.Path
			if projectID == "" {
				projectID = r.ProjectShiftID
			}
		}
	}
	if workDir == "" && projectID != "" {
		if repos, rErr := e.store.ListProjectRepos(ctx, projectID); rErr == nil && len(repos) > 0 {
			workDir = repos[0].Path
		} else if bindings, bErr := e.store.ListShiftBindingsByProject(ctx, projectID); bErr == nil && len(bindings) > 0 {
			workDir = bindings[0].WorkDir
		}
	}
	if proj.ProjectShiftID == "" && workDir != "" {
		if resolvedProj, _, bound, _ := e.ResolveBoundProject(ctx, workDir); bound {
			proj = resolvedProj
			projectID = resolvedProj.ProjectShiftID
		}
	}

	if projectID != "" && workDir != "" {
		e.SyncGitTouchedFiles(ctx, projectID, sessionID, workDir)
	}

	var (
		decisions []store.ShiftDecision
		rules     []store.ShiftRule
		nodes     []store.ShiftTaskNode
		touched   []store.ShiftTouchedFile
	)
	if projectID != "" {
		decisions, _ = e.store.ListShiftDecisions(ctx, projectID, true)
		rules, _ = e.store.ListShiftRules(ctx, projectID, "", true)
		nodes, _ = e.store.ListShiftTaskNodes(ctx, projectID, sessionID, 20)
		touched, _ = e.store.ListShiftTouchedFiles(ctx, projectID, sessionID, 20)
	}

	var recent []string
	if msgs, mErr := e.sessions.ShiftSessionMessages(ctx, sessionID, 50); mErr == nil {
		start := 0
		if len(msgs) > 8 {
			start = len(msgs) - 8
		}
		for _, m := range msgs[start:] {
			text := strings.TrimSpace(m.Text)
			if text == "" {
				continue
			}
			if chars := []rune(text); len(chars) > 220 {
				text = string(chars[:217]) + "..."
			}
			recent = append(recent, fmt.Sprintf("[%s] %s", m.Role, text))
		}
	}

	if fromDriver == "" {
		fromDriver = sess.Driver
	}

	snap := HandoffSnapshot{
		ProjectShiftID: projectID,
		ProjectName:    proj.Name,
		ActiveEnv:      sess.ActiveEnv,
		SessionID:      sessionID,
		FromDriver:     fromDriver,
		ToDriver:       toDriver,
		Objective:      sess.Prompt,
		Decisions:      decisions,
		Rules:          rules,
		TaskNodes:      nodes,
		TouchedFiles:   touched,
		RecentMessages: recent,
		GeneratedAt:    time.Now().UTC().Format(time.RFC3339),
	}

	var brief strings.Builder
	fmt.Fprintf(&brief, "Handoff from %s -> %s (Session %s)\n", fromDriver, toDriver, sessionID)
	if snap.Objective != "" {
		fmt.Fprintf(&brief, "- Original Objective: %s\n", strings.TrimSpace(snap.Objective))
	}
	if len(snap.RecentMessages) > 0 {
		brief.WriteString("- Recent Conversation Summary:\n")
		for _, msg := range snap.RecentMessages {
			fmt.Fprintf(&brief, "  * %s\n", msg)
		}
	}
	if len(snap.TaskNodes) > 0 {
		brief.WriteString("- Task Nodes:\n")
		for _, n := range snap.TaskNodes {
			fmt.Fprintf(&brief, "  * [%s] %s", n.Status, n.Title)
			if n.Summary != "" {
				fmt.Fprintf(&brief, " — %s", n.Summary)
			}
			brief.WriteByte('\n')
		}
	}
	if len(snap.TouchedFiles) > 0 {
		brief.WriteString("- Touched Workspace Files:\n")
		for _, f := range snap.TouchedFiles {
			fmt.Fprintf(&brief, "  * [%s] %s\n", f.ChangeType, f.FilePath)
		}
	}
	return snap, brief.String(), nil
}

// ParseRuleCategory normalizes user/MCP category names.
func ParseRuleCategory(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "CODE_STYLE", "SECURITY", "WORKFLOW", "FORBIDDEN":
		return strings.ToUpper(strings.TrimSpace(raw))
	default:
		return "WORKFLOW"
	}
}

// ParseRuleEnforcement normalizes user/MCP enforcement levels.
func ParseRuleEnforcement(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "STRICT_BLOCK", "STRICT":
		return "STRICT_BLOCK"
	default:
		return "ADVISORY"
	}
}

func fallbackDash(v string) string {
	if strings.TrimSpace(v) == "" {
		return "-"
	}
	return v
}
