package shiftcli

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/zl875136491/codecho-shift"
)

func (host Host) newShiftMigrate() *cobra.Command {
	var dryRun, asJSON bool
	cmd := &cobra.Command{
		Use:     "migrate",
		Aliases: []string{"migrate-legacy"},
		Short:   "Convert legacy shift_upsert_step records into Shift work items and handoffs",
		Args:    cobra.NoArgs,
		RunE: host.openEngine(func(cmd *cobra.Command, e *shift.Engine, _ []string) error {
			report, err := e.MigrateLegacyStepsToWorkItems(cmd.Context(), dryRun)
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(cmd, report)
			}
			out := cmd.OutOrStdout()
			mode := "applied"
			if report.DryRun {
				mode = "dry-run"
			}
			fmt.Fprintf(out, "Shift legacy step migration (%s): scanned=%d migrated=%d skipped=%d\n",
				mode, report.ScannedNodes, report.MigratedCount, report.SkippedExisting)
			for _, it := range report.Items {
				if it.Action == "skipped_existing" {
					continue
				}
				fmt.Fprintf(out, "  [%s] %s (%s) -> %s [%s]: %s\n",
					it.Action, it.StepID, it.ProjectID, it.WorkItemID, it.Status, it.Title)
			}
			return nil
		}),
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "preview conversion without modifying the database")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output migration report as JSON")
	return cmd
}
