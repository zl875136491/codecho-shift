package shiftcli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"
	"github.com/zl875136491/codecho-shift"
)

func (host Host) openEngine(run func(*cobra.Command, *shift.Engine, []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		db, err := host.Open()
		if err != nil {
			return err
		}
		defer db.Close()
		return run(cmd, shift.New(db.Store, db.SessionReader), args)
	}
}

func scopeFlags(cmd *cobra.Command, scope *shift.ScopeRequest, needsCheckout bool) {
	cmd.Flags().StringVar(&scope.Project, "project", "", "Shift project name or ID")
	cmd.Flags().StringVar(&scope.WorkDir, "workdir", "", "bound checkout directory")
	cmd.Flags().StringVar(&scope.EnvName, "tag", "", "Shift environment tag")
	cmd.PreRun = func(_ *cobra.Command, _ []string) {
		if scope.WorkDir != "" || scope.Project == "" || needsCheckout {
			scope.WorkDir = resolveCLIWorkDir(scope.WorkDir)
		}
	}
}

func readFlags(cmd *cobra.Command, req *shift.ReadRequest) {
	scopeFlags(cmd, &req.ScopeRequest, false)
	cmd.Flags().StringVar(&req.WorkItemID, "work-item", "", "stable Shift work item ID")
	cmd.Flags().StringVar(&req.HandoffID, "handoff", "", "exact handoff ID")
}

func printJSON(cmd *cobra.Command, value any) error {
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	return enc.Encode(value)
}

func (host Host) newShiftBrief() *cobra.Command {
	var req shift.ReadRequest
	cmd := &cobra.Command{Use: "brief", Short: "Read binding, hard rules, and the selected handoff", Args: cobra.NoArgs}
	readFlags(cmd, &req)
	cmd.RunE = host.openEngine(func(cmd *cobra.Command, e *shift.Engine, _ []string) error {
		result, err := e.Bootstrap(cmd.Context(), req)
		if err != nil {
			return err
		}
		return printJSON(cmd, result)
	})
	return cmd
}

func (host Host) newShiftSearch() *cobra.Command {
	var req shift.SearchRequest
	cmd := &cobra.Command{Use: "search [query...]", Short: "Search project evidence and capabilities and read the project brief"}
	readFlags(cmd, &req.ReadRequest)
	cmd.Flags().StringVar(&req.Intent, "intent", "", "task goal or question")
	cmd.Flags().StringSliceVar(&req.Kinds, "kind", nil, "filter by evidence kind (repeatable)")
	cmd.Flags().IntVar(&req.BudgetBytes, "budget-bytes", 0, "maximum compact JSON bytes for evidence")
	cmd.Flags().IntVar(&req.MaxResults, "limit", 0, "maximum evidence entries")
	cmd.RunE = host.openEngine(func(cmd *cobra.Command, e *shift.Engine, args []string) error {
		req.Queries = args
		result, err := e.Search(cmd.Context(), req)
		if err != nil {
			return err
		}
		return printJSON(cmd, result)
	})
	return cmd
}

func (host Host) newShiftWork() *cobra.Command {
	cmd := &cobra.Command{Use: "work", Short: "Manage cross-agent work items"}
	var createScope, closeScope shift.ScopeRequest
	var objective string
	create := &cobra.Command{Use: "create <title>", Short: "Create a stable work item", Args: cobra.ExactArgs(1)}
	scopeFlags(create, &createScope, false)
	create.Flags().StringVar(&objective, "objective", "", "brief task objective")
	create.RunE = host.openEngine(func(cmd *cobra.Command, e *shift.Engine, args []string) error {
		item, err := e.CreateWork(cmd.Context(), createScope, args[0], objective)
		if err != nil {
			return err
		}
		return printJSON(cmd, item)
	})
	closeCmd := &cobra.Command{Use: "close <work-item-id>", Short: "Close a work item", Args: cobra.ExactArgs(1)}
	scopeFlags(closeCmd, &closeScope, false)
	closeCmd.RunE = host.openEngine(func(cmd *cobra.Command, e *shift.Engine, args []string) error {
		item, err := e.CloseWork(cmd.Context(), closeScope, args[0])
		if err != nil {
			return err
		}
		return printJSON(cmd, item)
	})
	cmd.AddCommand(create, closeCmd)
	return cmd
}

func (host Host) newShiftHandoff() *cobra.Command {
	cmd := &cobra.Command{Use: "handoff", Short: "Publish structured handoffs between agents"}
	var scope shift.ScopeRequest
	var file string
	publish := &cobra.Command{Use: "publish", Short: "Append a handoff from JSON and capture this Git checkout", Args: cobra.NoArgs}
	scopeFlags(publish, &scope, true)
	publish.Flags().StringVar(&file, "file", "-", "JSON handoff file, or - for stdin")
	publish.RunE = host.openEngine(func(cmd *cobra.Command, e *shift.Engine, _ []string) error {
		src := cmd.InOrStdin()
		if file != "-" {
			f, err := os.Open(file)
			if err != nil {
				return err
			}
			defer f.Close()
			src = f
		}
		dec := json.NewDecoder(io.LimitReader(src, 48<<10))
		dec.DisallowUnknownFields()
		var req shift.PublishRequest
		if err := dec.Decode(&req); err != nil {
			return fmt.Errorf("read handoff JSON: %w", err)
		}
		var extra any
		if err := dec.Decode(&extra); err != io.EOF {
			return fmt.Errorf("expected one JSON handoff object")
		}
		// Like the MCP server, record the actual caller checkout, never a
		// branch or filesystem snapshot supplied in the handoff body.
		req.ScopeRequest = scope
		item, err := e.Publish(cmd.Context(), req)
		if err != nil {
			return err
		}
		return printJSON(cmd, item)
	})
	cmd.AddCommand(publish)
	return cmd
}
