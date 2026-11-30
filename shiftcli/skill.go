package shiftcli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zl875136491/codecho-shift/store"
)

func (host Host) newShiftSkill() *cobra.Command {
	cmd := &cobra.Command{Use: "skill", Short: "Manage reusable Shift project skills"}
	cmd.AddCommand(
		host.newShiftSkillList(),
		host.newShiftSkillGet(),
		host.newShiftSkillUpsert(),
		host.newShiftSkillSetActive(true),
		host.newShiftSkillSetActive(false),
		host.newShiftSkillDelete(),
	)
	return cmd
}

func (host Host) newShiftSkillList() *cobra.Command {
	var workdir, projectRef, tagFilter, status, query string
	var includeInactive bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List or search Shift project skills",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := host.Open()
			if err != nil {
				return err
			}
			defer st.Close()
			ctx := cmd.Context()
			proj, _, err := ResolveProject(ctx, st.Store, projectRef, workdir)
			if err != nil {
				return err
			}
			filterStatus := strings.TrimSpace(status)
			if filterStatus == "" && !includeInactive {
				filterStatus = "active"
			}
			skills, err := st.QueryShiftSkills(ctx, proj.ProjectShiftID, store.ShiftSkillQuery{
				Tag:    tagFilter,
				Status: filterStatus,
				Query:  query,
			})
			if err != nil {
				return err
			}
			for _, sk := range skills {
				fmt.Printf("%s  [%s] active=%v  %s", sk.ID, sk.Tag, sk.IsActive, sk.Name)
				if sk.Description != "" {
					fmt.Printf("  — %s", sk.Description)
				}
				fmt.Println()
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&includeInactive, "all", false, "include disabled skills")
	cmd.Flags().StringVar(&status, "status", "", "filter by status: active or inactive")
	cmd.Flags().StringVar(&query, "query", "", "search skills by keyword")
	cmd.Flags().StringVar(&tagFilter, "tag", "", "filter by tag")
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

func (host Host) newShiftSkillGet() *cobra.Command {
	var workdir, projectRef string
	cmd := &cobra.Command{
		Use:   "get <id_or_name>",
		Short: "Print a Shift project skill in JSON",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := host.Open()
			if err != nil {
				return err
			}
			defer st.Close()
			ctx := cmd.Context()
			proj, _, err := ResolveProject(ctx, st.Store, projectRef, workdir)
			if err != nil {
				return err
			}
			sk, found, err := st.GetShiftSkill(ctx, proj.ProjectShiftID, args[0])
			if err != nil {
				return err
			}
			if !found {
				return fmt.Errorf("skill %q not found in project %s", args[0], proj.Name)
			}
			return printJSON(cmd, sk)
		},
	}
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

func (host Host) newShiftSkillUpsert() *cobra.Command {
	var workdir, projectRef, skillID, name, description, content, pattern, tag string
	var tags []string
	var inactive bool
	cmd := &cobra.Command{
		Use:   "add",
		Short: "Create or update a Shift project skill",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(name) == "" {
				return fmt.Errorf("--name is required")
			}
			st, err := host.Open()
			if err != nil {
				return err
			}
			defer st.Close()
			ctx := cmd.Context()
			proj, _, err := ResolveProject(ctx, st.Store, projectRef, workdir)
			if err != nil {
				return err
			}
			sk, err := st.UpsertShiftSkill(ctx, store.ShiftSkill{
				ID:             skillID,
				ProjectShiftID: proj.ProjectShiftID,
				Tag:            tag,
				Name:           name,
				Description:    description,
				Content:        content,
				TriggerPattern: pattern,
				Tags:           tags,
				Source:         "cli",
				IsActive:       !inactive,
			})
			if err != nil {
				return err
			}
			return printJSON(cmd, sk)
		},
	}
	cmd.Flags().StringVar(&skillID, "id", "", "existing skill ID to update")
	cmd.Flags().StringVar(&name, "name", "", "skill name (required)")
	cmd.Flags().StringVar(&description, "desc", "", "short summary")
	cmd.Flags().StringVar(&content, "content", "", "full skill instructions or markdown body")
	cmd.Flags().StringVar(&pattern, "trigger", "", "trigger condition or command hint")
	cmd.Flags().StringVar(&tag, "tag", "", "primary category tag")
	cmd.Flags().StringSliceVar(&tags, "tags", nil, "additional keyword tags (repeatable)")
	cmd.Flags().BoolVar(&inactive, "inactive", false, "create or save in disabled state")
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

func (host Host) newShiftSkillSetActive(active bool) *cobra.Command {
	use := "enable <id_or_name>"
	short := "Enable a Shift project skill"
	if !active {
		use = "disable <id_or_name>"
		short = "Disable a Shift project skill"
	}
	var workdir, projectRef string
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := host.Open()
			if err != nil {
				return err
			}
			defer st.Close()
			ctx := cmd.Context()
			proj, _, err := ResolveProject(ctx, st.Store, projectRef, workdir)
			if err != nil {
				return err
			}
			sk, err := st.SetShiftSkillActive(ctx, proj.ProjectShiftID, args[0], active)
			if err != nil {
				return err
			}
			fmt.Printf("Skill %s (%s) active=%v\n", sk.Name, sk.ID, sk.IsActive)
			return nil
		},
	}
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

func (host Host) newShiftSkillDelete() *cobra.Command {
	var workdir, projectRef string
	cmd := &cobra.Command{
		Use:   "delete <id_or_name>",
		Short: "Delete a Shift project skill",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := host.Open()
			if err != nil {
				return err
			}
			defer st.Close()
			ctx := cmd.Context()
			proj, _, err := ResolveProject(ctx, st.Store, projectRef, workdir)
			if err != nil {
				return err
			}
			if err := st.DeleteShiftSkill(ctx, proj.ProjectShiftID, args[0]); err != nil {
				return err
			}
			fmt.Printf("Deleted skill %s\n", args[0])
			return nil
		},
	}
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}
