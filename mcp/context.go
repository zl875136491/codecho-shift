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

// ShiftContextBlockForWorkDir loads the Shift context projection without
// creating a brand-new database file if none exists on disk.
func ShiftContextBlockForWorkDir(workDir, shiftEnv, handoffBrief string, open OpenExistingStore) string {
	handoff := strings.TrimSpace(handoffBrief)
	if strings.TrimSpace(workDir) == "" {
		if handoff != "" {
			return "<CodawayShiftContext>\nCross-Agent Handoff Brief:\n" + handoff + "\n</CodawayShiftContext>"
		}
		return ""
	}
	anchor, hasAnchor, _ := shift.ReadAnchor(workDir)

	st, closeStore, err := open()
	if err != nil || st == nil {
		if hasAnchor {
			var b strings.Builder
			b.WriteString("<CodawayShiftContext>\n")
			fmt.Fprintf(&b, "Project: %s (ID: %s)\n", anchor.ProjectName, anchor.ProjectShiftID)
			if prof := shift.ScanWorkspaceProfile(context.Background(), workDir); len(prof.Modules) > 0 || prof.RepoGuidance != "" {
				if prof.RepoGuidance != "" {
					fmt.Fprintf(&b, "Repo Conventions: %s\n", prof.RepoGuidance)
				}
				for _, m := range prof.Modules {
					fmt.Fprintf(&b, "Module %s (%s): check %s\n", m.RelPath, m.Stack, strings.Join(m.CheckCommands, "; "))
				}
			}
			if handoff != "" {
				b.WriteString("Cross-Agent Handoff Brief:\n" + handoff + "\n")
			}
			b.WriteString("</CodawayShiftContext>")
			return b.String()
		}
		if handoff != "" {
			return "<CodawayShiftContext>\nCross-Agent Handoff Brief:\n" + handoff + "\n</CodawayShiftContext>"
		}
		return ""
	}
	defer closeStore()

	brief := shift.New(st, nil).BuildProjectContextBrief(context.Background(), workDir, "", shiftEnv, handoff)
	return strings.TrimSpace(brief)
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
