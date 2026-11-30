package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/zl875136491/codecho-shift"
	"github.com/zl875136491/codecho-shift/store"
)

// OpenExistingStore opens a database only if it already exists.
type OpenExistingStore func() (*store.Store, func() error, error)

// ShiftContextBlockForWorkDir renders the same bootstrap used by independent
// clients, without opening a database when Shift has not been configured.
func ShiftContextBlockForWorkDir(workDir, shiftEnv, handoffBrief string, open OpenExistingStore) string {
	handoffBrief = strings.TrimSpace(handoffBrief)
	var body string
	if strings.TrimSpace(workDir) != "" {
		st, closeStore, err := open()
		if err == nil && st != nil {
			defer closeStore()
			engine := shift.New(st, nil)
			view, err := engine.Bootstrap(context.Background(), shift.ReadRequest{
				ScopeRequest: shift.ScopeRequest{WorkDir: workDir, EnvName: shiftEnv},
			})
			if err == nil {
				body = renderBootstrap(view)
			} else if _, _, bound, checkErr := engine.ResolveBoundProject(context.Background(), workDir); bound || checkErr != nil {
				body = "Shift bootstrap unavailable. Read the project rules before protected operations."
			}
		} else if _, hasAnchor, _ := shift.ReadAnchor(workDir); hasAnchor {
			body = "Shift is bound but its rules could not be loaded. Read them before protected operations."
		}
	}
	if handoffBrief != "" {
		body = strings.TrimSpace(body + "\n\nWorker session handoff (auxiliary):\n" + handoffBrief)
	}
	if body == "" {
		return ""
	}
	return "<CodawayShiftContext>\n" + body + "\n</CodawayShiftContext>"
}

func renderBootstrap(view shift.Bootstrap) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Project: %s (%s)\n", view.ProjectName, view.ProjectID)
	fmt.Fprintf(&b, "Checkout: %s [branch=%s, HEAD=%s, env=%s]\n", view.Checkout.Root, view.Checkout.Branch, view.Checkout.Head, view.Tag)
	for _, rule := range view.HardRules {
		fmt.Fprintf(&b, "Hard rule %s: %s\n", rule.ID, rule.Rule)
		if rule.Pattern != "" {
			fmt.Fprintf(&b, "  trigger: %s\n", rule.Pattern)
		}
	}
	for _, m := range view.Modules {
		fmt.Fprintf(&b, "Module %s: %s\n", m.RelPath, strings.Join(m.CheckCommands, "; "))
	}
	for _, sk := range view.Skills {
		fmt.Fprintf(&b, "Skill %s (%s): %s\n", sk.Name, sk.ID, strings.TrimSpace(sk.Description))
		if sk.TriggerPattern != "" {
			fmt.Fprintf(&b, "  trigger: %s\n", sk.TriggerPattern)
		}
	}
	for _, candidate := range view.Candidates {
		fmt.Fprintf(&b, "Open work candidate %s: %s\n", candidate.ID, candidate.Title)
	}
	if view.WorkItem != nil {
		fmt.Fprintf(&b, "Open work candidate %s: %s. Use it only if it matches the user task.\n", view.WorkItem.ID, view.WorkItem.Title)
	}
	if view.Handoff != nil {
		fmt.Fprintf(&b, "Latest handoff for that work: %s (%s). Checkout comparison: %s.\n", view.Handoff.ID, view.Handoff.Author, view.Comparison.Status)
		fmt.Fprintf(&b, "Handoff summary: %s\n", view.Handoff.Summary)
		for _, step := range view.Handoff.NextSteps {
			fmt.Fprintf(&b, "Next: %s\n", step)
		}
		for _, check := range view.Handoff.Verification {
			fmt.Fprintf(&b, "Verification: %s [%s]\n", check.Command, check.Status)
		}
	}
	b.WriteString("When project evidence or a handoff is needed, call shift_search_context once with your queries or work_item_id. Without MCP use codecho shift search.")
	return b.String()
}

// ShiftNonSecretEnvForWorkDir returns non-sensitive environment variables
// (CODAWAY_PROJECT_SHIFT_ID, CODAWAY_PROJECT_NAME, optional CODAWAY_SHIFT_TAG)
// for a bound workDir without leaking INJECT_ONLY secrets into interactive shells.
func ShiftNonSecretEnvForWorkDir(workDir, tagFilter string, open OpenExistingStore) []string {
	if strings.TrimSpace(workDir) == "" {
		return nil
	}
	st, closeStore, err := open()
	if err != nil || st == nil {
		return nil
	}
	defer closeStore()

	proj, _, bound, err := shift.New(st, nil).ResolveBoundProject(context.Background(), workDir)
	if err != nil || !bound {
		return nil
	}
	out := []string{
		"CODAWAY_PROJECT_SHIFT_ID=" + proj.ProjectShiftID,
		"CODAWAY_PROJECT_NAME=" + proj.Name,
	}
	if tag := strings.TrimSpace(tagFilter); tag != "" {
		out = append(out, "CODAWAY_SHIFT_TAG="+tag)
	}
	return out
}
