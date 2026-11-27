package shift

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zl875136491/codecho-shift/store"
)

// LegacyMigrationItem summarizes the disposition of one legacy shift_task_nodes row.
type LegacyMigrationItem struct {
	StepID     string `json:"step_id"`
	ProjectID  string `json:"project_id"`
	WorkItemID string `json:"work_item_id,omitempty"`
	HandoffID  string `json:"handoff_id,omitempty"`
	Status     string `json:"status"`
	Action     string `json:"action"` // "migrated" | "would_migrate" | "skipped_existing"
	Title      string `json:"title"`
}

// LegacyMigrationReport summarizes converting legacy shift_upsert_step records
// into Shift work items and handoffs.
type LegacyMigrationReport struct {
	DryRun          bool                  `json:"dry_run"`
	ScannedNodes    int                   `json:"scanned_nodes"`
	MigratedCount   int                   `json:"migrated_count"`
	SkippedExisting int                   `json:"skipped_existing"`
	Items           []LegacyMigrationItem `json:"items,omitempty"`
}

// MigrateLegacyStepsToWorkItems idempotently converts legacy shift_task_nodes rows
// (written by pre-v2 shift_upsert_step MCP calls) into durable shift_work_items
// and shift_handoffs so shift_bootstrap and shift_search_context can discover them.
func (e *Engine) MigrateLegacyStepsToWorkItems(ctx context.Context, dryRun bool) (LegacyMigrationReport, error) {
	if e == nil || e.store == nil {
		return LegacyMigrationReport{}, errors.New("shift: store unavailable")
	}
	projects, err := e.store.ListShiftProjects(ctx)
	if err != nil {
		return LegacyMigrationReport{}, err
	}
	if err := e.store.EnsureWorkItems(ctx); err != nil {
		return LegacyMigrationReport{}, err
	}

	type repoBinding struct {
		repoID string
		path   string
		family string
	}
	projRepo := make(map[string]repoBinding, len(projects))
	referencedSteps := make(map[string]bool)
	for _, p := range projects {
		repos, rErr := e.store.ListProjectRepos(ctx, p.ProjectShiftID)
		if rErr == nil && len(repos) > 0 {
			chosen := repos[0]
			for _, r := range repos {
				if r.IsPrimary {
					chosen = r
					break
				}
			}
			projRepo[p.ProjectShiftID] = repoBinding{
				repoID: chosen.ID,
				path:   chosen.Path,
				family: repoFamilyAt(ctx, chosen.Path),
			}
		}
		handoffs, hErr := e.store.ListHandoffs(ctx, p.ProjectShiftID, 10000)
		if hErr == nil {
			for _, h := range handoffs {
				for _, ev := range h.Evidence {
					if stepID, ok := strings.CutPrefix(strings.TrimSpace(ev), "step_id:"); ok {
						referencedSteps[strings.TrimSpace(stepID)] = true
					}
				}
			}
		}
	}

	nodes, err := e.store.ListAllShiftTaskNodes(ctx, "")
	if err != nil {
		return LegacyMigrationReport{}, err
	}

	report := LegacyMigrationReport{
		DryRun:       dryRun,
		ScannedNodes: len(nodes),
		Items:        make([]LegacyMigrationItem, 0, len(nodes)),
	}

	for _, node := range nodes {
		workID := legacyStepWorkID(node.ID)
		hoID := legacyStepHandoffID(node.ID)
		workStatus := legacyWorkStatus(node.Status)

		if referencedSteps[node.ID] {
			report.SkippedExisting++
			report.Items = append(report.Items, LegacyMigrationItem{
				StepID:    node.ID,
				ProjectID: node.ProjectShiftID,
				Status:    workStatus,
				Action:    "skipped_existing",
				Title:     node.Title,
			})
			continue
		}
		if existing, wErr := e.store.WorkItem(ctx, node.ProjectShiftID, workID); wErr == nil && existing.ID != "" {
			report.SkippedExisting++
			report.Items = append(report.Items, LegacyMigrationItem{
				StepID:     node.ID,
				ProjectID:  node.ProjectShiftID,
				WorkItemID: existing.ID,
				Status:     existing.Status,
				Action:     "skipped_existing",
				Title:      node.Title,
			})
			continue
		}

		if dryRun {
			report.MigratedCount++
			report.Items = append(report.Items, LegacyMigrationItem{
				StepID:     node.ID,
				ProjectID:  node.ProjectShiftID,
				WorkItemID: workID,
				HandoffID:  hoID,
				Status:     workStatus,
				Action:     "would_migrate",
				Title:      node.Title,
			})
			continue
		}

		rb := projRepo[node.ProjectShiftID]
		ts := node.UpdatedAt.UTC().Truncate(time.Millisecond)
		if ts.IsZero() {
			ts = time.Now().UTC().Truncate(time.Millisecond)
		}
		title := clip(strings.TrimSpace(node.Title), 200)
		if title == "" {
			title = clip("Legacy step "+node.ID, 200)
		}
		summary := strings.TrimSpace(node.Summary)
		if summary == "" {
			summary = title
		}
		objective := clip(summary, 1600)
		author := strings.TrimSpace(node.DriverUsed)
		if author == "" {
			author = "legacy-shift-mcp"
		}
		notes := []string{
			fmt.Sprintf("Migrated from legacy shift_upsert_step (step_id=%s, status=%s, order=%d)", node.ID, strings.ToUpper(strings.TrimSpace(node.Status)), node.StepOrder),
		}
		var verification []store.WorkVerification
		if cmd := strings.TrimSpace(node.CommandSnippet); cmd != "" {
			verification = []store.WorkVerification{{
				Command: clip(cmd, 300),
				Status:  legacyVerifyStatus(node.Status),
				Summary: "Recorded on legacy shift_upsert_step",
			}}
		}

		workItem := store.WorkItem{
			ID:         workID,
			ProjectID:  node.ProjectShiftID,
			RepoID:     rb.repoID,
			RepoFamily: rb.family,
			Title:      title,
			Objective:  objective,
			Status:     workStatus,
			CreatedAt:  ts,
			UpdatedAt:  ts,
		}
		handoff := store.Handoff{
			ID:           hoID,
			WorkItemID:   workID,
			Author:       author,
			SessionID:    strings.TrimSpace(node.SessionID),
			Summary:      summary,
			Notes:        notes,
			Evidence:     slices.Clip([]string{"step_id:" + node.ID}),
			Verification: verification,
			Checkout: store.CheckoutSnapshot{
				Root:   rb.path,
				RepoID: rb.repoID,
			},
			PublishedAt: ts,
		}
		inserted, insErr := e.store.InsertMigratedWorkItemAndHandoff(ctx, workItem, handoff)
		if insErr != nil {
			return report, fmt.Errorf("migrate legacy step %s: %w", node.ID, insErr)
		}
		action := "migrated"
		if inserted {
			report.MigratedCount++
		} else {
			action = "skipped_existing"
			report.SkippedExisting++
		}
		report.Items = append(report.Items, LegacyMigrationItem{
			StepID:     node.ID,
			ProjectID:  node.ProjectShiftID,
			WorkItemID: workID,
			HandoffID:  hoID,
			Status:     workStatus,
			Action:     action,
			Title:      title,
		})
	}
	return report, nil
}

func legacyStepWorkID(stepID string) string {
	sum := sha256.Sum256([]byte("legacy-step-work:" + stepID))
	return "work_leg_" + hex.EncodeToString(sum[:8])
}

func legacyStepHandoffID(stepID string) string {
	sum := sha256.Sum256([]byte("legacy-step-handoff:" + stepID))
	return "ho_leg_" + hex.EncodeToString(sum[:8])
}

func legacyWorkStatus(nodeStatus string) string {
	if strings.EqualFold(strings.TrimSpace(nodeStatus), "COMPLETED") {
		return "closed"
	}
	return "open"
}

func legacyVerifyStatus(nodeStatus string) string {
	switch strings.ToUpper(strings.TrimSpace(nodeStatus)) {
	case "COMPLETED":
		return "passed"
	case "FAILED":
		return "failed"
	default:
		return "not_run"
	}
}
