package store_test

import (
	"context"
	"strings"
	"testing"

	"github.com/ncruces/go-sqlite3/driver"
	"github.com/zl875136491/codecho-shift/store"
)

func openSkillTestStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	db, err := driver.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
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
	proj, err := st.CreateShiftProject(context.Background(), store.ShiftProject{Name: "skill-proj"})
	if err != nil {
		t.Fatal(err)
	}
	return st, proj.ProjectShiftID
}

func TestShiftSkillsCRUDFilterAndMigration(t *testing.T) {
	ctx := context.Background()
	st, projectID := openSkillTestStore(t)

	// EnsureSkills must remain idempotent even on already migrated DBs.
	if err := st.EnsureSkills(ctx); err != nil {
		t.Fatalf("EnsureSkills: %v", err)
	}

	created, err := st.UpsertShiftSkill(ctx, store.ShiftSkill{
		ProjectShiftID: projectID,
		Tag:            "ios",
		Name:           "SwiftUI-BottomRail",
		Description:    "Keep Liquid Glass rail pinned cleanly",
		Content:        "Reuse LiquidGlassBottomBarSpec everywhere.",
		TriggerPattern: "ProjectDetailView",
		Tags:           []string{"swiftui", "ui", "UI"},
		Source:         "pocket",
		IsActive:       true,
	})
	if err != nil {
		t.Fatalf("UpsertShiftSkill create: %v", err)
	}
	if !strings.HasPrefix(created.ID, "skl_") {
		t.Fatalf("expected skl_ prefix ID, got %q", created.ID)
	}
	if len(created.Tags) != 2 {
		t.Fatalf("expected deduplicated tags, got %+v", created.Tags)
	}

	// Case-insensitive name upsert updates existing row in place.
	updatedByName, err := st.UpsertShiftSkill(ctx, store.ShiftSkill{
		ProjectShiftID: projectID,
		Tag:            "ios",
		Name:           "swiftui-bottomrail",
		Description:    "Updated summary",
		Content:        "Updated body with swift test checklist",
		Tags:           []string{"swiftui", "pocket"},
		IsActive:       true,
	})
	if err != nil {
		t.Fatalf("UpsertShiftSkill update by name: %v", err)
	}
	if updatedByName.ID != created.ID {
		t.Fatalf("expected same ID %q on case-insensitive upsert, got %q", created.ID, updatedByName.ID)
	}
	if updatedByName.Source != "pocket" {
		t.Fatalf("expected existing source to be preserved, got %q", updatedByName.Source)
	}

	second, err := st.UpsertShiftSkill(ctx, store.ShiftSkill{
		ProjectShiftID: projectID,
		Tag:            "go",
		Name:           "Go-CPS-Parity",
		Description:    "Sync worker & pipe payloads cleanly",
		Content:        "Run cmp after editing cps payloads.go.",
		IsActive:       false,
	})
	if err != nil {
		t.Fatalf("second UpsertShiftSkill: %v", err)
	}

	// Rename by ID colliding with existing name must error cleanly.
	_, err = st.UpsertShiftSkill(ctx, store.ShiftSkill{
		ID:             second.ID,
		ProjectShiftID: projectID,
		Name:           "swiftui-bottomrail",
		IsActive:       false,
	})
	if err == nil {
		t.Fatal("expected duplicate skill name error when renaming to existing skill")
	}

	// Query by tag (both primary tag and secondary tags[]), status, and query tokens.
	bySecondaryTag, err := st.QueryShiftSkills(ctx, projectID, store.ShiftSkillQuery{Tag: "pocket"})
	if err != nil || len(bySecondaryTag) != 1 || bySecondaryTag[0].ID != created.ID {
		t.Fatalf("expected tag=pocket match, got len=%d err=%v", len(bySecondaryTag), err)
	}
	byInactive, err := st.QueryShiftSkills(ctx, projectID, store.ShiftSkillQuery{Status: "inactive", Query: "payloads"})
	if err != nil || len(byInactive) != 1 || byInactive[0].ID != second.ID {
		t.Fatalf("expected status=inactive query=payloads match, got %+v err=%v", byInactive, err)
	}

	// Toggle active state.
	reEnabled, err := st.SetShiftSkillActive(ctx, projectID, second.ID, true)
	if err != nil || !reEnabled.IsActive {
		t.Fatalf("SetShiftSkillActive: %+v err=%v", reEnabled, err)
	}

	// Case-insensitive get + delete.
	fetched, found, err := st.GetShiftSkill(ctx, projectID, "go-cps-parity")
	if err != nil || !found || fetched.ID != second.ID {
		t.Fatalf("GetShiftSkill by name: found=%v err=%v", found, err)
	}
	if err := st.DeleteShiftSkill(ctx, projectID, "GO-CPS-PARITY"); err != nil {
		t.Fatalf("DeleteShiftSkill: %v", err)
	}
	if _, found, err := st.GetShiftSkillByID(ctx, projectID, second.ID); err != nil || found {
		t.Fatalf("expected deleted skill to be gone, found=%v err=%v", found, err)
	}
}
