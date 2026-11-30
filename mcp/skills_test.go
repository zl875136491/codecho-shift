package mcp_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ncruces/go-sqlite3/driver"
	shift "github.com/zl875136491/codecho-shift"
	shiftmcp "github.com/zl875136491/codecho-shift/mcp"
	"github.com/zl875136491/codecho-shift/store"
)

func openMCPSkillEnv(t *testing.T) (*store.Store, *shift.Engine, store.ShiftProject, string) {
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
	if err := st.EnsureWorkItems(context.Background()); err != nil {
		t.Fatal(err)
	}
	eng := shift.New(st, nil)
	dir := shift.CanonicalWorkDir(t.TempDir())
	proj, err := eng.InitProject(context.Background(), dir, "mcp-skills-proj", "")
	if err != nil {
		t.Fatal(err)
	}
	return st, eng, proj, dir
}

func TestSkillMCPToolsBootstrapAndSearch(t *testing.T) {
	ctx := context.Background()
	st, eng, proj, dir := openMCPSkillEnv(t)
	opts := shiftmcp.Scope{ProjectShiftID: proj.ProjectShiftID, WorkDir: dir}

	for _, name := range []string{
		shiftmcp.ToolShiftListSkills,
		shiftmcp.ToolShiftUpsertSkill,
		shiftmcp.ToolShiftDeleteSkill,
	} {
		if !shiftmcp.IsTool(name) {
			t.Fatalf("expected IsTool(%q) = true", name)
		}
	}

	upsertArgs, _ := json.Marshal(map[string]any{
		"name":            "Release-Checklist",
		"description":     "Verify cross-repo checks before push",
		"content":         "Run ./scripts/check-all across pipe worker pocket desktop.",
		"trigger_pattern": "release",
		"tag":             "ops",
		"tags":            []string{"ci", "checks"},
	})
	out, isErr := shiftmcp.ExecuteToolCall(ctx, st, eng, opts, shiftmcp.ToolShiftUpsertSkill, upsertArgs)
	if isErr || !strings.Contains(out, "Release-Checklist") {
		t.Fatalf("ToolShiftUpsertSkill failed: isErr=%v out=%s", isErr, out)
	}
	var saved store.ShiftSkill
	if err := json.Unmarshal([]byte(out), &saved); err != nil {
		t.Fatalf("unmarshal saved skill: %v\n%s", err, out)
	}

	// Bootstrap includes lightweight SkillExcerpt and search_context indexes "skill" kind.
	brief, err := eng.Bootstrap(ctx, shift.ReadRequest{ScopeRequest: shift.ScopeRequest{WorkDir: dir}})
	if err != nil || len(brief.Skills) != 1 || brief.Skills[0].ID != saved.ID {
		t.Fatalf("expected skill in Bootstrap: %+v err=%v", brief.Skills, err)
	}
	searchRes, err := eng.Search(ctx, shift.SearchRequest{
		ReadRequest: shift.ReadRequest{ScopeRequest: shift.ScopeRequest{WorkDir: dir}},
		Queries:     []string{"check-all"},
		Kinds:       []string{"skill"},
	})
	if err != nil || len(searchRes.Hits) != 1 || searchRes.Hits[0].Kind != "skill" {
		t.Fatalf("expected skill hit from Search: %+v err=%v", searchRes.Hits, err)
	}

	// Context block renders Skill excerpt.
	ctxBlock := shiftmcp.ShiftContextBlockForWorkDir(dir, "", "", func() (*store.Store, func() error, error) {
		return st, func() error { return nil }, nil
	})
	if !strings.Contains(ctxBlock, "Skill Release-Checklist") {
		t.Fatalf("expected Skill line in context block:\n%s", ctxBlock)
	}

	// Partial update by skill_id preserves unspecified fields and active state.
	editArgs, _ := json.Marshal(map[string]any{
		"skill_id":    saved.ID,
		"description": "Verify cross-repo check-all cleanly",
	})
	out, isErr = shiftmcp.ExecuteToolCall(ctx, st, eng, opts, shiftmcp.ToolShiftUpsertSkill, editArgs)
	if isErr || !strings.Contains(out, "check-all cleanly") || !strings.Contains(out, "scripts/check-all") {
		t.Fatalf("partial ToolShiftUpsertSkill failed: isErr=%v out=%s", isErr, out)
	}

	// List & get via ToolShiftListSkills, then delete via ToolShiftDeleteSkill.
	listArgs, _ := json.Marshal(map[string]any{"query": "cleanly", "tag": "ci"})
	out, isErr = shiftmcp.ExecuteToolCall(ctx, st, eng, opts, shiftmcp.ToolShiftListSkills, listArgs)
	if isErr || !strings.Contains(out, saved.ID) {
		t.Fatalf("ToolShiftListSkills query failed: isErr=%v out=%s", isErr, out)
	}

	delArgs, _ := json.Marshal(map[string]any{"skill_id": saved.ID})
	out, isErr = shiftmcp.ExecuteToolCall(ctx, st, eng, opts, shiftmcp.ToolShiftDeleteSkill, delArgs)
	if isErr {
		t.Fatalf("ToolShiftDeleteSkill failed: %s", out)
	}
	if _, found, err := st.GetShiftSkillByID(ctx, proj.ProjectShiftID, saved.ID); err != nil || found {
		t.Fatalf("expected skill deleted, found=%v err=%v", found, err)
	}
}
