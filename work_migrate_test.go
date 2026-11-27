package shift

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zl875136491/codecho-shift/store"
)

func TestMigrateLegacyStepsToWorkItemsAndSearch(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	e := New(db, nil)

	root := t.TempDir()
	initGitRepo(t, root)
	writeFixture(t, root, "README.md", "base\n")
	gitTest(t, root, "add", "README.md")
	gitTest(t, root, "commit", "-m", "Base")

	proj, err := e.InitProject(ctx, root, "legacy-mig", "")
	if err != nil {
		t.Fatal(err)
	}

	// Simulate an already-converted work item referencing step_existing via Evidence.
	existingWork, err := e.CreateWork(ctx, ScopeRequest{WorkDir: root}, "Existing modern work", "Already migrated")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Publish(ctx, PublishRequest{
		ScopeRequest: ScopeRequest{WorkDir: root},
		WorkItemID:   existingWork.ID,
		Summary:      "Existing handoff",
		Evidence:     []string{"step_id:step_existing"},
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := db.UpsertShiftTaskNode(ctx, store.ShiftTaskNode{
		ID:             "step_existing",
		ProjectShiftID: proj.ProjectShiftID,
		Title:          "Already converted step",
		Status:         "COMPLETED",
		Summary:        "Should not duplicate",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertShiftTaskNode(ctx, store.ShiftTaskNode{
		ID:             "step_done_hist",
		ProjectShiftID: proj.ProjectShiftID,
		Title:          "Historical Harbor TLS rollout",
		Status:         "COMPLETED",
		CommandSnippet: "nginx -t",
		Summary:        "Completed TLS cutover on Harbor proxy",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpsertShiftTaskNode(ctx, store.ShiftTaskNode{
		ID:             "step_open_pend",
		ProjectShiftID: proj.ProjectShiftID,
		Title:          "Pending QA verification",
		Status:         "PENDING",
		Summary:        "Waiting for browser regression pass",
	}); err != nil {
		t.Fatal(err)
	}

	dryReport, err := e.MigrateLegacyStepsToWorkItems(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if dryReport.ScannedNodes != 3 || dryReport.MigratedCount != 2 || dryReport.SkippedExisting != 1 {
		t.Fatalf("unexpected dry-run report: %+v", dryReport)
	}

	report, err := e.MigrateLegacyStepsToWorkItems(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if report.MigratedCount != 2 || report.SkippedExisting != 1 {
		t.Fatalf("unexpected apply report: %+v", report)
	}

	// Second run is strictly idempotent.
	second, err := e.MigrateLegacyStepsToWorkItems(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if second.MigratedCount != 0 || second.SkippedExisting != 3 {
		t.Fatalf("expected idempotent second run, got: %+v", second)
	}

	allItems, err := db.ListWorkItems(ctx, proj.ProjectShiftID, false, 10)
	if err != nil || len(allItems) != 3 {
		t.Fatalf("expected 3 total work items (1 pre-existing + 2 migrated), got %d (%v)", len(allItems), err)
	}

	searchRes, err := e.Search(ctx, SearchRequest{
		ReadRequest: ReadRequest{ScopeRequest: ScopeRequest{WorkDir: root}},
		Queries:     []string{"Harbor TLS", "browser regression"},
	})
	if err != nil {
		t.Fatal(err)
	}
	joined, _ := db.ListHandoffs(ctx, proj.ProjectShiftID, 10)
	if len(joined) != 3 {
		t.Fatalf("expected 3 handoffs total, got %d", len(joined))
	}
	if len(searchRes.Hits) < 2 {
		t.Fatalf("expected migrated historical work/handoffs in search hits, got: %+v", searchRes.Hits)
	}

	// Verify pagination & CompareHandoffToCheckout sanitize internal hashes.
	page1, more1, err := db.WorkItemsPage(ctx, proj.ProjectShiftID, "", 2, 0, "")
	if err != nil || !more1 || len(page1) != 2 {
		t.Fatalf("unexpected page1: len=%d more=%v err=%v", len(page1), more1, err)
	}
	last1 := page1[len(page1)-1]
	page2, more2, err := db.WorkItemsPage(ctx, proj.ProjectShiftID, "", 2, last1.CreatedAt.UnixMilli(), last1.ID)
	if err != nil || more2 || len(page2) != 1 {
		t.Fatalf("unexpected page2: len=%d more=%v err=%v", len(page2), more2, err)
	}
	seen := []string{page1[0].ID, page1[1].ID, page2[0].ID}
	if slices.Contains(seen, "") || len(slices.Compact(seen)) != 3 {
		t.Fatalf("unexpected paginated IDs: %v", seen)
	}

	writeFixture(t, root, "README.md", "modified\n")
	h, comp, err := e.CompareHandoffToCheckout(ctx, proj.ProjectShiftID, joined[0].ID, root)
	if err != nil {
		t.Fatal(err)
	}
	if h.Checkout.Family != "" || (len(h.Checkout.Files) > 0 && h.Checkout.Files[0].Digest != "") {
		t.Fatalf("expected checkout metadata stripped of digests/family: %+v", h.Checkout)
	}
	if comp == nil {
		t.Fatalf("expected comparison when compareWorkDir supplied")
	}
}

func TestWorkAndWorkLogsKeysetPaginationAcrossSameTimestamp(t *testing.T) {
	ctx := context.Background()
	db := openTestStore(t)
	e := New(db, nil)
	root := t.TempDir()
	proj, err := e.InitProject(ctx, root, "page-ties", "")
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	for i := range 5 {
		w := store.WorkItem{
			ID:        fmt.Sprintf("work_%d", i),
			ProjectID: proj.ProjectShiftID,
			Title:     fmt.Sprintf("Task %d", i),
			Status:    "open",
			CreatedAt: ts,
			UpdatedAt: ts,
		}
		h := store.Handoff{
			ID:          fmt.Sprintf("ho_%d", i),
			WorkItemID:  w.ID,
			Summary:     "sum",
			PublishedAt: ts,
		}
		if _, err := db.InsertMigratedWorkItemAndHandoff(ctx, w, h); err != nil {
			t.Fatal(err)
		}
		if _, err := db.AppendAgentWorkLog(ctx, store.AgentWorkLog{
			ID:             fmt.Sprintf("wlog_%d", i),
			ProjectShiftID: proj.ProjectShiftID,
			Driver:         "CODEX",
			EventType:      "TURN_DONE",
			Summary:        strings.Repeat("ok", 2),
			CreatedAt:      ts,
		}); err != nil {
			t.Fatal(err)
		}
	}

	var gotWork []string
	var afterTs int64
	var afterID string
	for {
		page, more, err := db.WorkItemsPage(ctx, proj.ProjectShiftID, "", 2, afterTs, afterID)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range page {
			gotWork = append(gotWork, w.ID)
		}
		if !more {
			break
		}
		afterTs = page[len(page)-1].CreatedAt.UnixMilli()
		afterID = page[len(page)-1].ID
	}
	if len(gotWork) != 5 {
		t.Fatalf("expected all 5 work items without ties dropped, got %v", gotWork)
	}

	var gotLogs []string
	afterTs, afterID = 0, ""
	for {
		page, more, err := db.WorkLogsPage(ctx, proj.ProjectShiftID, 2, afterTs, afterID)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range page {
			gotLogs = append(gotLogs, l.ID)
		}
		if !more {
			break
		}
		afterTs = page[len(page)-1].CreatedAt.UnixMilli()
		afterID = page[len(page)-1].ID
	}
	if len(gotLogs) != 5 {
		t.Fatalf("expected all 5 work logs without ties dropped, got %v", gotLogs)
	}
}
