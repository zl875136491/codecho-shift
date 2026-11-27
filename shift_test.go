package shift

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ncruces/go-sqlite3/driver"
	"github.com/zl875136491/codecho-shift/store"
)

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	db, err := driver.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	st, err := store.New(db, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := store.MigrateV11(tx); err != nil {
		t.Fatal(err)
	}
	if err := st.MigrateV12(tx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureWorkItems(context.Background()); err != nil {
		t.Fatal(err)
	}
	return st
}

func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	if out, err := exec.Command("git", "-C", dir, "init", "-b", "main").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v (%s)", err, out)
	}
	_ = exec.Command("git", "-C", dir, "config", "user.name", "Tester").Run()
	_ = exec.Command("git", "-C", dir, "config", "user.email", "test@example.com").Run()
}

func TestShiftInitScanBindingAndGitZeroPollution(t *testing.T) {
	st := openTestStore(t)
	eng := New(st, nil)
	ctx := context.Background()

	work := t.TempDir()
	initGitRepo(t, work)
	_ = os.WriteFile(filepath.Join(work, "CLAUDE.md"), []byte("# Engineering Rules\nAlways preserve existing tests.\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(work, "source_code", "worker"), 0o755)
	_ = os.WriteFile(filepath.Join(work, "source_code", "worker", "go.mod"), []byte("module example.com/codaway-worker\n\ngo 1.24\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(work, "source_code", "worker", "scripts"), 0o755)
	_ = os.WriteFile(filepath.Join(work, "source_code", "worker", "scripts", "check"), []byte("#!/bin/sh\n"), 0o755)
	_ = exec.Command("git", "-C", work, "add", "-A").Run()
	_ = exec.Command("git", "-C", work, "commit", "-m", "init repo").Run()

	// Unbound dir triggers strict binding requirement
	_, _, req, err := eng.VerifyOrRequireBinding(ctx, work)
	if err != nil {
		t.Fatal(err)
	}
	if req == nil || req.Reason != "NO_SHIFT_ID_FOUND" {
		t.Fatalf("expected NO_SHIFT_ID_FOUND binding prompt, got %+v", req)
	}

	// Init creates project, default envs, scans modules/guidance, and leaves git status clean
	proj, err := eng.InitProject(ctx, work, "codaway-mono", "dev")
	if err != nil {
		t.Fatalf("InitProject failed: %v", err)
	}
	if _, err := eng.InitProject(ctx, t.TempDir(), "codaway-mono", "dev"); !errors.Is(err, store.ErrShiftProjectNameConflict) {
		t.Fatalf("expected duplicate name conflict, got %v", err)
	}

	// Verify git status is completely clean (zero pollution)
	stOut, err := exec.Command("git", "-C", work, "status", "--porcelain").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(stOut)) != "" {
		t.Fatalf("expected clean git status after InitProject, got:\n%s", stOut)
	}

	// Verify anchor exists and VerifyOrRequireBinding now passes cleanly
	anchor, ok, err := ReadAnchor(work)
	if err != nil || !ok || anchor.ProjectShiftID != proj.ProjectShiftID {
		t.Fatalf("unexpected anchor: %+v ok=%v err=%v", anchor, ok, err)
	}
	boundProj, _, req2, err := eng.VerifyOrRequireBinding(ctx, work)
	if err != nil || req2 != nil || boundProj == nil || boundProj.ProjectShiftID != proj.ProjectShiftID {
		t.Fatalf("expected valid binding after init, proj=%+v req=%+v err=%v", boundProj, req2, err)
	}

	// Worktree binding shares same project_shift_id
	wtDir := filepath.Join(t.TempDir(), "wt-feature")
	if out, err := exec.Command("git", "-C", work, "worktree", "add", "-b", "feat/x", wtDir).CombinedOutput(); err != nil {
		t.Fatalf("worktree add: %v (%s)", err, out)
	}
	wtProj, err := eng.BindExistingProject(ctx, wtDir, "codaway-mono")
	if err != nil || wtProj.ProjectShiftID != proj.ProjectShiftID {
		t.Fatalf("BindExistingProject failed: %+v err=%v", wtProj, err)
	}
	wtStatus, err := exec.Command("git", "-C", wtDir, "status", "--porcelain").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(wtStatus)) != "" {
		t.Fatalf("expected clean worktree git status, got:\n%s", wtStatus)
	}

	// Verify scanned profile and BuildProjectContextBrief contain critical info
	brief := eng.BuildProjectContextBrief(ctx, work, "", "", "")
	for _, needle := range []string{"codaway-mono", "codaway-worker", "./scripts/check", "CLAUDE.md", "Always preserve existing tests"} {
		if !strings.Contains(brief, needle) {
			t.Fatalf("expected brief to contain %q:\n%s", needle, brief)
		}
	}

	// Deleting local anchor heals from shift_bindings; unbind forces interception again
	_ = RemoveAnchor(wtDir)
	healed, _, reqHeal, err := eng.VerifyOrRequireBinding(ctx, wtDir)
	if err != nil || reqHeal != nil || healed == nil || healed.ProjectShiftID != proj.ProjectShiftID {
		t.Fatalf("expected healing from shift_bindings, got healed=%+v req=%+v err=%v", healed, reqHeal, err)
	}
	if err := eng.UnbindWorkDir(ctx, wtDir); err != nil {
		t.Fatal(err)
	}
	_, _, reqAfterUnbind, err := eng.VerifyOrRequireBinding(ctx, wtDir)
	if err != nil || reqAfterUnbind == nil || len(reqAfterUnbind.ExistingProjects) == 0 {
		t.Fatalf("expected binding prompt after unbind with existing projects listed, got %+v err=%v", reqAfterUnbind, err)
	}
}

func TestRunCommandWithEnvRulesAndRedaction(t *testing.T) {
	st := openTestStore(t)
	eng := New(st, nil)
	ctx := context.Background()

	work := t.TempDir()
	proj, err := eng.InitProject(ctx, work, "sec-proj", "")
	if err != nil {
		t.Fatal(err)
	}

	secret := "sk-prod-live-987654321!@#"
	if err := st.SetShiftCredential(ctx, proj.ProjectShiftID, "prod", "API_TOKEN", "stripe", "INJECT_ONLY", secret); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddShiftRule(ctx, store.ShiftRule{
		ProjectShiftID: proj.ProjectShiftID,
		Tag:            "prod",
		Category:       "FORBIDDEN",
		Enforcement:    "STRICT_BLOCK",
		TriggerPattern: `rm\s+-rf\s+/`,
		RuleText:       "Never run destructive root rm on prod",
	}); err != nil {
		t.Fatal(err)
	}

	// STRICT_BLOCK intercepts dangerous command
	_, err = RunCommandWithEnv(ctx, st, proj.ProjectShiftID, "prod", "rm -rf /var/tmp", work)
	var viol *RuleViolationError
	if !errors.As(err, &viol) {
		t.Fatalf("expected RuleViolationError, got %v", err)
	}

	// Safe command receives decrypted env var AND redacts raw/b64/url representations from stdout
	b64 := base64.StdEncoding.EncodeToString([]byte(secret))
	esc := url.QueryEscape(secret)
	cmd := fmt.Sprintf("printf 'raw=%%s b64=%%s url=%%s' \"$API_TOKEN\" %q %q", b64, esc)
	res, err := RunCommandWithEnv(ctx, st, proj.ProjectShiftID, "prod", cmd, work)
	if err != nil {
		t.Fatalf("RunCommandWithEnv failed: %v (out=%s)", err, res.Output)
	}
	if strings.Contains(res.Output, secret) || strings.Contains(res.Output, b64) || strings.Contains(res.Output, esc) {
		t.Fatalf("secret leaked in output: %s", res.Output)
	}
	if strings.Count(res.Output, "***[REDACTED:API_TOKEN]***") != 3 {
		t.Fatalf("expected 3 redaction markers, got: %s", res.Output)
	}
}

func TestRunPipelineApprovalPreParamsAndRollback(t *testing.T) {
	st := openTestStore(t)
	eng := New(st, nil)
	ctx := context.Background()

	work := t.TempDir()
	proj, err := eng.InitProject(ctx, work, "pipe-proj", "")
	if err != nil {
		t.Fatal(err)
	}

	preSchema, _ := json.Marshal([]PipelineParamSpec{{Name: "tag", Required: true}})
	steps, _ := json.Marshal([]PipelineStep{
		{ID: "s1", Title: "Tag release", Command: "echo deploying-{{tag}} > deployed.txt"},
		{ID: "s2", Title: "Verify", Command: "exit 1"},
	})
	if _, err := st.UpsertShiftPipeline(ctx, store.ShiftPipeline{
		ProjectShiftID:   proj.ProjectShiftID,
		Tag:              "prod",
		Name:             "deploy",
		PreParamsSchema:  string(preSchema),
		OrderedSteps:     string(steps),
		RollbackCmd:      "echo rolled-back-{{tag}} > rollback.txt",
		RequiresApproval: true,
	}); err != nil {
		t.Fatal(err)
	}

	// Missing required param fails before execution
	if _, err := RunPipeline(ctx, st, proj.ProjectShiftID, "prod", "deploy", work, nil, func(string, string) error { return nil }); err == nil {
		t.Fatal("expected missing pre-param error")
	}

	// Nil approval handler when pipeline requires approval fails closed
	if _, err := RunPipeline(ctx, st, proj.ProjectShiftID, "prod", "deploy", work, map[string]string{"tag": "v1.2"}, nil); err == nil {
		t.Fatal("expected fail-closed approval error")
	}

	// With approval, step 1 runs, step 2 fails, rollback triggers
	approvedCount := 0
	res, err := RunPipeline(ctx, st, proj.ProjectShiftID, "prod", "deploy", work, map[string]string{"tag": "v1.2"}, func(string, string) error {
		approvedCount++
		return nil
	})
	if err == nil {
		t.Fatal("expected step 2 failure")
	}
	if approvedCount != 1 || !res.RolledBack {
		t.Fatalf("expected 1 approval and rollback, got approved=%d res=%+v", approvedCount, res)
	}
	rb, err := os.ReadFile(filepath.Join(work, "rollback.txt"))
	if err != nil || strings.TrimSpace(string(rb)) != "rolled-back-v1.2" {
		t.Fatalf("expected rollback file, got %q err=%v", rb, err)
	}
}

func TestBuildHandoffSnapshot(t *testing.T) {
	st := openTestStore(t)
	eng := New(st, nil)
	ctx := context.Background()

	work := t.TempDir()
	initGitRepo(t, work)
	proj, err := eng.InitProject(ctx, work, "handoff-app", "")
	if err != nil {
		t.Fatal(err)
	}
	repos, err := st.ListProjectRepos(ctx, proj.ProjectShiftID)
	if err != nil || len(repos) == 0 {
		t.Fatalf("expected project repo created by InitProject: %+v %v", repos, err)
	}
	eng = New(st, testSessionReader{session: Session{
		WorkspaceID:    repos[0].ID,
		DefaultRepoID:  repos[0].ID,
		ProjectShiftID: proj.ProjectShiftID,
		Driver:         "CLAUDE_CODE",
		Prompt:         "Implement auth middleware",
	}})
	_, _ = st.RecordShiftDecision(ctx, store.ShiftDecision{ProjectShiftID: proj.ProjectShiftID, Topic: "Auth", Choice: "Ed25519"}, "")
	_, _ = st.UpsertShiftTaskNode(ctx, store.ShiftTaskNode{
		ID: "n1", ProjectShiftID: proj.ProjectShiftID, SessionID: "sess_1", StepOrder: 1, Title: "Write verifier", Status: "COMPLETED",
	})

	snap, brief, err := eng.BuildHandoffSnapshot(ctx, "sess_1", "CLAUDE_CODE", "CODEX")
	if err != nil {
		t.Fatal(err)
	}
	if snap.ProjectShiftID != proj.ProjectShiftID || len(snap.Decisions) != 1 || !strings.Contains(brief, "Implement auth middleware") || !strings.Contains(brief, "[assistant] Verifier ready") {
		t.Fatalf("unexpected snapshot/brief: snap=%+v\nbrief=%s", snap, brief)
	}

}

func TestInitProjectAutoGitAndSubRepoDiscoveryAndLocalIgnore(t *testing.T) {
	st := openTestStore(t)
	eng := New(st, nil)
	ctx := context.Background()

	// Root directory has NO .git initially, and contains two nested git subprojects.
	rootDir := t.TempDir()
	apiSub := filepath.Join(rootDir, "services", "api-worker")
	iosSub := filepath.Join(rootDir, "apps", "ios-pocket")
	if err := os.MkdirAll(apiSub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(iosSub, 0o755); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, apiSub)
	_ = exec.Command("git", "-C", apiSub, "remote", "add", "origin", "https://example.com/api-worker.git").Run()
	_ = os.WriteFile(filepath.Join(apiSub, "go.mod"), []byte("module example.com/api\n\ngo 1.24\n"), 0o644)
	_ = os.WriteFile(filepath.Join(apiSub, "dirty_sub.txt"), []byte("dirty in subrepo\n"), 0o644)

	initGitRepo(t, iosSub)
	_ = os.WriteFile(filepath.Join(iosSub, "Package.swift"), []byte("// swift-tools-version:6.0\n"), 0o644)

	proj, err := eng.InitProject(ctx, rootDir, "suite-root", "")
	if err != nil {
		t.Fatalf("InitProject without pre-existing git failed: %v", err)
	}

	// 1. Root project should now have local .git initialized automatically.
	if _, err := os.Stat(filepath.Join(rootDir, ".git")); err != nil {
		t.Fatalf("expected .git initialized automatically in rootDir: %v", err)
	}

	// 2. Project profile and description must reflect auto-git + subprojects.
	prof := ParseProjectProfile(proj.ProfileJSON)
	if !prof.AutoGitInitialized {
		t.Fatalf("expected AutoGitInitialized=true in profile: %+v", prof)
	}
	if len(prof.SubRepos) != 2 {
		t.Fatalf("expected 2 discovered subrepos in profile, got %d (%+v)", len(prof.SubRepos), prof.SubRepos)
	}
	for _, sub := range prof.SubRepos {
		if !sub.IgnoredInRoot {
			t.Fatalf("expected subrepo %s marked IgnoredInRoot=true", sub.RelPath)
		}
	}
	if proj.Description == "" || !strings.Contains(proj.Description, "Git") {
		t.Fatalf("expected supplemented description on project, got %q", proj.Description)
	}

	// 3. Project repos list must include root primary repo + both subprojects.
	repos, err := st.ListProjectRepos(ctx, proj.ProjectShiftID)
	if err != nil {
		t.Fatal(err)
	}
	if len(repos) != 3 {
		t.Fatalf("expected 3 project repos (1 root + 2 subprojects), got %d: %+v", len(repos), repos)
	}

	// 4. Root local git info/exclude ignores subprojects so root `git status` shows zero overlap.
	excludeBytes, err := os.ReadFile(filepath.Join(rootDir, ".git", "info", "exclude"))
	if err != nil {
		t.Fatal(err)
	}
	excludeText := string(excludeBytes)
	if !strings.Contains(excludeText, "services/api-worker/") || !strings.Contains(excludeText, "apps/ios-pocket/") {
		t.Fatalf("expected subprojects in root .git/info/exclude, got:\n%s", excludeText)
	}
	stOut, err := exec.Command("git", "-C", rootDir, "status", "--porcelain").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stOut), "services/api-worker") || strings.Contains(string(stOut), "apps/ios-pocket") {
		t.Fatalf("expected nested git subprojects ignored in root git status, got:\n%s", stOut)
	}

	// 5. Subrepo directory binding resolves to the same parent Shift project automatically.
	resolvedProj, resolvedRepo, bound, err := eng.ResolveBoundProject(ctx, apiSub)
	if err != nil || !bound || resolvedProj.ProjectShiftID != proj.ProjectShiftID || resolvedRepo.Path != CanonicalWorkDir(apiSub) {
		t.Fatalf("expected subrepo to resolve to parent project: bound=%v proj=%+v repo=%+v err=%v", bound, resolvedProj, resolvedRepo, err)
	}
}

type testSessionReader struct{ session Session }

func (r testSessionReader) ShiftLatestSessionID(context.Context, string) (string, error) {
	return "sess_1", nil
}

func (r testSessionReader) ShiftSession(_ context.Context, id string) (Session, bool, error) {
	return r.session, id == "sess_1", nil
}

func (r testSessionReader) ShiftSessionMessages(_ context.Context, _ string, _ int) ([]SessionMessage, error) {
	return []SessionMessage{{Role: "assistant", Text: "Verifier ready"}}, nil
}
