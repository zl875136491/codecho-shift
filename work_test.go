package shift

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zl875136491/codecho-shift/store"
)

func gitTest(t *testing.T, dir string, args ...string) {
	t.Helper()
	if raw, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, raw)
	}
}

func writeFixture(t *testing.T, root, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWorkItemCrossWorktreeHandoff(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	e := New(db, nil)
	root := t.TempDir()
	initGitRepo(t, root)
	writeFixture(t, root, "README.md", "base version\n")
	gitTest(t, root, "add", "README.md")
	gitTest(t, root, "commit", "-m", "Base")
	proj, err := e.InitProject(ctx, root, "handoff", "")
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "receiver")
	gitTest(t, root, "worktree", "add", "-b", "receiver", target)
	target = CanonicalWorkDir(target)
	_, err = db.AddShiftRule(ctx, store.ShiftRule{ProjectShiftID: proj.ProjectShiftID, Enforcement: "STRICT_BLOCK",
		Category: "WORKFLOW", RuleText: "Protected rule survives all evidence budgets", TriggerPattern: "restricted"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := e.CreateWork(ctx, ScopeRequest{WorkDir: root}, "First task", "Test project handoff")
	if err != nil {
		t.Fatal(err)
	}
	parallel, err := e.CreateWork(ctx, ScopeRequest{WorkDir: target}, "Parallel task", "")
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, root, "README.md", "new working version\n")
	writeFixture(t, root, "draft.txt", "untracked content\n")
	req := PublishRequest{
		ScopeRequest: ScopeRequest{WorkDir: root}, WorkItemID: task.ID, Author: "fixture-agent",
		Summary: "Setup complete", NextSteps: []string{"Add the final check"},
		Verification: []store.WorkVerification{{Command: "go test ./...", Status: "not_run"}},
	}
	handoff, err := e.Publish(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	brief, err := e.Bootstrap(ctx, ReadRequest{ScopeRequest: ScopeRequest{WorkDir: target}})
	if err != nil {
		t.Fatal(err)
	}
	if brief.Selection != "choose_work_item" || len(brief.Candidates) != 2 || brief.Handoff != nil {
		t.Fatalf("ambiguous tasks must not be auto-selected: %+v", brief)
	}
	brief, err = e.Bootstrap(ctx, ReadRequest{ScopeRequest: ScopeRequest{WorkDir: target}, HandoffID: handoff.ID})
	if err != nil {
		t.Fatal(err)
	}
	if brief.WorkItem.ID != task.ID || brief.Checkout.Root != target || brief.Checkout.Branch != "receiver" ||
		brief.Comparison == nil || brief.Comparison.Status != "changes_missing_or_different" ||
		!slices.Contains(brief.Comparison.MissingFiles, "draft.txt") || !slices.Contains(brief.Comparison.DifferentFiles, "README.md") {
		t.Fatalf("unexpected receiver checkout comparison: %+v, %+v", brief, brief.Comparison)
	}
	if len(brief.HardRules) != 1 || brief.Handoff.NextSteps[0] != "Add the final check" {
		t.Fatalf("missing authority or continuation: %+v", brief)
	}
	if _, err := e.Publish(ctx, req); err == nil {
		t.Fatal("stale producer must not replace a handoff")
	}
	req.PreviousID, req.WorkDir = handoff.ID, target
	next, err := e.Publish(ctx, req)
	if err != nil || next.PreviousID != handoff.ID {
		t.Fatalf("receiver could not append handoff: %+v %v", next, err)
	}
	if _, err := e.CloseWork(ctx, ScopeRequest{WorkDir: target}, parallel.ID); err != nil {
		t.Fatal(err)
	}
	brief, err = e.Bootstrap(ctx, ReadRequest{ScopeRequest: ScopeRequest{WorkDir: target}})
	if err != nil || brief.WorkItem == nil || brief.WorkItem.ID != task.ID || brief.Handoff.ID != next.ID {
		t.Fatalf("remaining task should be discoverable: %+v %v", brief, err)
	}
	if _, err := e.Bootstrap(ctx, ReadRequest{ScopeRequest: ScopeRequest{WorkDir: t.TempDir()}}); err == nil {
		t.Fatal("unbound directory must never fall back to the only project")
	}
	other := t.TempDir()
	if _, err := e.InitProject(ctx, other, "separate", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Bootstrap(ctx, ReadRequest{ScopeRequest: ScopeRequest{WorkDir: other, Project: proj.ProjectShiftID}}); err == nil {
		t.Fatal("directory/project mismatch accepted")
	}
	if _, err := e.Bootstrap(ctx, ReadRequest{ScopeRequest: ScopeRequest{WorkDir: other}, HandoffID: handoff.ID}); err == nil {
		t.Fatal("handoff leaked into a different project")
	}
}

func TestSearchCJKLiveCheckoutAndEvidenceBudget(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	e := New(db, nil)
	root := t.TempDir()
	initGitRepo(t, root)
	writeFixture(t, root, "README.md", "# Worktree handoff\nHydrogen 凭据说明：只记录可验证的结果。\n")
	gitTest(t, root, "add", "README.md")
	gitTest(t, root, "commit", "-m", "Base")
	proj, err := e.InitProject(ctx, root, "search", "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.AddShiftRule(ctx, store.ShiftRule{ProjectShiftID: proj.ProjectShiftID, Enforcement: "STRICT_BLOCK",
		Category: "SECURITY", RuleText: strings.Repeat("必须读取硬规则。", 120)})
	if err != nil {
		t.Fatal(err)
	}
	const secret = "test-fixture-must-not-be-indexed"
	if err := db.SetShiftCredential(ctx, proj.ProjectShiftID, "dev", "FIXTURE_TOKEN", "test", "INJECT_ONLY", secret); err != nil {
		t.Fatal(err)
	}
	req := SearchRequest{ReadRequest: ReadRequest{ScopeRequest: ScopeRequest{WorkDir: root}},
		Queries: []string{"凭据", "Hydrogen 凭据"}, Kinds: []string{"document"}, BudgetBytes: 1000}
	result, err := e.Search(ctx, req)
	if err != nil || len(result.Hits) == 0 || result.Hits[0].Kind != "document" ||
		!strings.Contains(result.Hits[0].Text, "凭据说明") || len(result.Bootstrap.HardRules) != 1 {
		t.Fatalf("expected matching local evidence and unconditional policy: %+v %v", result, err)
	}
	writeFixture(t, root, "README.md", "# Receiver checkout\nHydrogen 凭据轮换说明，已改。\n")
	result, err = e.Search(ctx, req)
	if err != nil || len(result.Hits) == 0 || !strings.Contains(result.Hits[0].Text, "凭据轮换") {
		t.Fatalf("cached evidence ignored an uncommitted worktree change: %+v %v", result, err)
	}
	req.BudgetBytes = 260
	result, err = e.Search(ctx, req)
	raw, marshalErr := json.Marshal(result.Hits)
	if err != nil || marshalErr != nil || len(raw) > req.BudgetBytes || len(result.Bootstrap.HardRules) != 1 {
		t.Fatalf("evidence budget must never trim policy: %d bytes, %+v %v %v", len(raw), result, err, marshalErr)
	}
	req.Queries, req.Kinds = []string{secret}, nil
	result, err = e.Search(ctx, req)
	raw, _ = json.Marshal(result)
	if err != nil || strings.Contains(string(raw), secret) || strings.Contains(string(raw), "FIXTURE_TOKEN") {
		t.Fatal("credential contents or keys leaked into general search")
	}
}
