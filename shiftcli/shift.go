package shiftcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/zl875136491/codecho-shift"
	"github.com/zl875136491/codecho-shift/store"
	"golang.org/x/term"
)

// Database is an open project store and the host services used by the Shift CLI.
type Database struct {
	*store.Store
	shift.SessionReader
	Close func() error
}

// Host provides the database and optional post-bind integration for the Shift CLI.
type Host struct {
	Open      func() (Database, error)
	AfterBind func()
}

// NewCommand builds the Shift command group. Hosts may register more subcommands.
func NewCommand(host Host) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "shift",
		Short: "Codaway Shift: cross-agent project context, repos, credentials, rules & session handoff",
	}
	cmd.AddCommand(
		host.newShiftBrief(),
		host.newShiftSearch(),
		host.newShiftWork(),
		host.newShiftHandoff(),
		host.newShiftMigrate(),
		host.newShiftList(),
		host.newShiftStatus(),
		host.newShiftInit(),
		host.newShiftBind(),
		host.newShiftUnbind(),
		host.newShiftScan(),
		host.newShiftExport(),
		host.newShiftRepo(),
		host.newShiftServer(),
		host.newShiftCred(),
		host.newShiftRule(),
		host.newShiftDecision(),
		host.newShiftPipeline(),
		host.newShiftSkill(),
	)
	return cmd
}

func resolveCLIWorkDir(workdir string) string {
	if strings.TrimSpace(workdir) != "" {
		return shift.CanonicalWorkDir(workdir)
	}
	cwd, _ := os.Getwd()
	return shift.CanonicalWorkDir(cwd)
}

// ResolveProject looks up an explicit project or the binding for workdir.
func ResolveProject(ctx context.Context, st *store.Store, projectRef, workdir string) (store.ShiftProject, string, error) {
	eng := shift.New(st, nil)
	dir := resolveCLIWorkDir(workdir)
	if strings.TrimSpace(projectRef) != "" {
		proj, ok, err := eng.LookupProject(ctx, projectRef)
		if err != nil {
			return store.ShiftProject{}, dir, err
		}
		if !ok {
			return store.ShiftProject{}, dir, fmt.Errorf("shift project %q not found", projectRef)
		}
		return proj, dir, nil
	}
	proj, _, bound, err := eng.ResolveBoundProject(ctx, dir)
	if err != nil {
		return store.ShiftProject{}, dir, err
	}
	if !bound {
		return store.ShiftProject{}, dir, fmt.Errorf("directory %s is not bound to a Shift project; run `codecho shift init --workdir %s` or `codecho shift bind <project> --workdir %s`", dir, dir, dir)
	}
	return proj, dir, nil
}

// --- list & status --------------------------------------------------------

func (host Host) newShiftList() *cobra.Command {
	var fullPaths, asJSON bool
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List all Shift projects and their associated Git repositories",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := host.Open()
			if err != nil {
				return err
			}
			defer st.Close()
			ctx := cmd.Context()
			projects, err := st.ListShiftProjects(ctx)
			if err != nil {
				return err
			}
			entries := make([]shiftListEntry, 0, len(projects))
			for _, p := range projects {
				repos, rErr := st.ListProjectRepos(ctx, p.ProjectShiftID)
				if rErr != nil {
					return rErr
				}
				entries = append(entries, shiftListEntry{Project: p, Repos: repos})
			}
			if asJSON {
				return printShiftListJSON(entries)
			}
			if len(entries) == 0 {
				fmt.Println("No Shift projects initialized yet. Run `codecho shift init` inside a project directory.")
				return nil
			}
			homeDir, _ := os.UserHomeDir()
			useColor := os.Getenv("NO_COLOR") == "" && term.IsTerminal(int(os.Stdout.Fd()))
			fmt.Print(formatShiftList(entries, shiftListFormatOptions{
				HomeDir:   homeDir,
				FullPaths: fullPaths,
				Color:     useColor,
			}))
			return nil
		},
	}
	cmd.Flags().BoolVar(&fullPaths, "full", false, "show full filesystem paths for every repository")
	cmd.Flags().BoolVar(&asJSON, "json", false, "output projects and repositories as JSON")
	return cmd
}

type shiftListEntry struct {
	Project store.ShiftProject
	Repos   []store.ProjectRepo
}

type shiftListFormatOptions struct {
	HomeDir   string
	FullPaths bool
	Color     bool
}

func printShiftListJSON(entries []shiftListEntry) error {
	type jsonRepo struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		Path      string `json:"path"`
		Role      string `json:"role,omitempty"`
		IsPrimary bool   `json:"is_primary"`
	}
	type jsonProject struct {
		ProjectShiftID string     `json:"project_shift_id"`
		Name           string     `json:"name"`
		Description    string     `json:"description,omitempty"`
		GitRemoteURL   string     `json:"git_remote_url,omitempty"`
		DefaultEnv     string     `json:"default_env,omitempty"`
		Repos          []jsonRepo `json:"repos"`
	}
	out := make([]jsonProject, 0, len(entries))
	for _, entry := range entries {
		repos := make([]jsonRepo, 0, len(entry.Repos))
		for _, r := range entry.Repos {
			repos = append(repos, jsonRepo{
				ID:        r.ID,
				Name:      r.Name,
				Path:      r.Path,
				Role:      r.Role,
				IsPrimary: r.IsPrimary,
			})
		}
		out = append(out, jsonProject{
			ProjectShiftID: entry.Project.ProjectShiftID,
			Name:           entry.Project.Name,
			Description:    entry.Project.Description,
			GitRemoteURL:   entry.Project.GitRemoteURL,
			DefaultEnv:     entry.Project.DefaultEnv,
			Repos:          repos,
		})
	}
	raw, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(raw))
	return nil
}

func formatShiftList(entries []shiftListEntry, opts shiftListFormatOptions) string {
	style := func(code, text string) string {
		if !opts.Color || text == "" {
			return text
		}
		return "\033[" + code + "m" + text + "\033[0m"
	}

	maxProjNameWidth := 0
	for _, entry := range entries {
		if w := utf8.RuneCountInString(entry.Project.Name); w > maxProjNameWidth {
			maxProjNameWidth = w
		}
	}
	if maxProjNameWidth > 32 {
		maxProjNameWidth = 32
	}

	var b strings.Builder
	b.WriteString(style("1", fmt.Sprintf("Shift Projects (%d)", len(entries))))
	b.WriteString("\n\n")

	for idx, entry := range entries {
		p := entry.Project
		repos := entry.Repos
		if idx > 0 {
			b.WriteByte('\n')
		}

		paddedName := padRightRunes(p.Name, maxProjNameWidth)
		b.WriteString(style("1;36", paddedName))
		b.WriteString("  ")
		b.WriteString(style("2", p.ProjectShiftID))

		repoUnit := "repos"
		if len(repos) == 1 {
			repoUnit = "repo"
		}
		meta := []string{fmt.Sprintf("%d %s", len(repos), repoUnit)}
		if env := strings.TrimSpace(p.DefaultEnv); env != "" {
			meta = append(meta, "env="+env)
		}
		if remote := strings.TrimSpace(p.GitRemoteURL); remote != "" {
			meta = append(meta, "remote="+remote)
		}
		b.WriteString(style("2", "  ·  "+strings.Join(meta, "  ·  ")))
		b.WriteByte('\n')

		primaryPath := primaryRepoPath(repos)
		type repoRow struct {
			plainLabel  string
			styledLabel string
			displayPath string
		}
		rows := make([]repoRow, 0, len(repos))
		maxLabelWidth := 0
		for _, r := range repos {
			plainLabel := r.Name
			styledLabel := r.Name
			if r.IsPrimary {
				plainLabel += " [PRIMARY]"
				styledLabel += " " + style("32", "[PRIMARY]")
			}
			if role := strings.TrimSpace(r.Role); role != "" {
				plainLabel += " [" + role + "]"
				styledLabel += " " + style("33", "["+role+"]")
			}

			dp := resolveRepoDisplayPath(r, primaryPath, opts)
			if dp != "" {
				if w := utf8.RuneCountInString(plainLabel); w > maxLabelWidth {
					maxLabelWidth = w
				}
			}
			rows = append(rows, repoRow{
				plainLabel:  plainLabel,
				styledLabel: styledLabel,
				displayPath: dp,
			})
		}

		for i, row := range rows {
			branch := "├─ "
			if i == len(rows)-1 {
				branch = "└─ "
			}
			b.WriteString("  ")
			b.WriteString(style("2", branch))
			b.WriteString(row.styledLabel)
			if row.displayPath != "" {
				if gap := maxLabelWidth - utf8.RuneCountInString(row.plainLabel); gap > 0 {
					b.WriteString(strings.Repeat(" ", gap))
				}
				b.WriteString("  ")
				b.WriteString(style("2", row.displayPath))
			}
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func primaryRepoPath(repos []store.ProjectRepo) string {
	for _, r := range repos {
		if r.IsPrimary && strings.TrimSpace(r.Path) != "" {
			return filepath.Clean(r.Path)
		}
	}
	return ""
}

func resolveRepoDisplayPath(r store.ProjectRepo, primaryPath string, opts shiftListFormatOptions) string {
	cleaned := filepath.Clean(r.Path)
	if opts.FullPaths {
		return cleaned
	}
	if primaryPath == "" || r.IsPrimary {
		return abbreviateHomePath(cleaned, opts.HomeDir)
	}
	if rel, err := filepath.Rel(primaryPath, cleaned); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		slashRel := filepath.ToSlash(rel)
		// Omit redundant path when nested directly under primary and name already matches relpath.
		if slashRel == r.Name {
			return ""
		}
		return "./" + slashRel
	}
	return abbreviateHomePath(cleaned, opts.HomeDir)
}

func abbreviateHomePath(path, homeDir string) string {
	if homeDir == "" {
		return path
	}
	homeClean := filepath.Clean(homeDir)
	if path == homeClean {
		return "~"
	}
	prefix := homeClean + string(os.PathSeparator)
	if strings.HasPrefix(path, prefix) {
		return "~" + string(os.PathSeparator) + strings.TrimPrefix(path, prefix)
	}
	return path
}

func padRightRunes(s string, width int) string {
	if gap := width - utf8.RuneCountInString(s); gap > 0 {
		return s + strings.Repeat(" ", gap)
	}
	return s
}

func (host Host) newShiftStatus() *cobra.Command {
	var workdir, projectRef, tagFilter string
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Inspect Shift binding, associated repos, profile, rules, decisions, infra and task steps",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := host.Open()
			if err != nil {
				return err
			}
			defer st.Close()
			ctx := cmd.Context()
			proj, dir, err := ResolveProject(ctx, st.Store, projectRef, workdir)
			if err != nil {
				return err
			}
			anchor, hasAnchor, anchorErr := shift.ReadAnchor(dir)
			anchorState := "missing"
			if hasAnchor && anchorErr == nil {
				anchorState = fmt.Sprintf("ok (%s/.codaway/shift_info.yaml)", dir)
			} else if anchorErr != nil {
				anchorState = fmt.Sprintf("invalid (%v)", anchorErr)
			} else if anchor.ProjectShiftID != "" {
				anchorState = "stale"
			}

			fmt.Printf("Project:    %s (%s)\n", proj.Name, proj.ProjectShiftID)
			fmt.Printf("Directory:  %s\n", dir)
			fmt.Printf("Anchor:     %s\n", anchorState)
			if proj.GitRemoteURL != "" {
				fmt.Printf("GitRemote:  %s\n", proj.GitRemoteURL)
			}

			repos, _ := st.ListProjectRepos(ctx, proj.ProjectShiftID)
			if len(repos) > 0 {
				fmt.Println("\nRepositories:")
				for _, r := range repos {
					prim := ""
					if r.IsPrimary {
						prim = " [PRIMARY]"
					}
					role := ""
					if r.Role != "" {
						role = " role=" + r.Role
					}
					fmt.Printf("  - %s (%s)%s%s -> %s\n", r.Name, r.ID, prim, role, r.Path)
				}
			}

			prof := shift.ParseProjectProfile(proj.ProfileJSON)
			if len(prof.Modules) > 0 {
				fmt.Println("\nModules:")
				for _, m := range prof.Modules {
					fmt.Printf("  - %s (%s) [%s]", m.RelPath, m.Stack, m.Name)
					if len(m.CheckCommands) > 0 {
						fmt.Printf("  check: %s", strings.Join(m.CheckCommands, "; "))
					}
					fmt.Println()
				}
			}

			servers, _ := st.ListShiftServers(ctx, proj.ProjectShiftID, tagFilter)
			if len(servers) > 0 {
				fmt.Println("\nServers:")
				for _, srv := range servers {
					fmt.Printf("  - %-12s tag=%-6s role=%-6s approval=%v %s@%s:%d deploy=%s service=%s\n",
						srv.Name, srv.Tag, srv.Role, srv.RequiresApproval, srv.SSHUser, srv.Host, srv.Port, srv.DeployPath, srv.ServiceName)
				}
			}

			creds, _ := st.ListShiftCredentialsMeta(ctx, proj.ProjectShiftID, tagFilter)
			if len(creds) > 0 {
				fmt.Println("\nCredentials (masked preview / redacted metadata only):")
				for _, c := range creds {
					fmt.Printf("  - %-20s tag=%-6s provider=%-10s policy=%-14s preview=%s value=[REDACTED]\n",
						c.KeyName, c.Tag, c.Provider, c.ExposePolicy, c.MaskedPreview)
				}
			}

			rules, _ := st.ListShiftRules(ctx, proj.ProjectShiftID, tagFilter, true)
			if len(rules) > 0 {
				fmt.Println("\nActive Rules:")
				for _, r := range rules {
					fmt.Printf("  - %s [%s/%s] %s\n", r.ID, r.Enforcement, r.Category, r.RuleText)
				}
			}

			decisions, _ := st.ListShiftDecisions(ctx, proj.ProjectShiftID, true)
			if len(decisions) > 0 {
				fmt.Println("\nArchitecture Decisions:")
				for _, d := range decisions {
					fmt.Printf("  - %s: %s (%s)\n", d.Topic, d.Choice, d.Rationale)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	cmd.Flags().StringVar(&tagFilter, "tag", "", "filter by tag")
	cmd.Flags().StringVar(&tagFilter, "env", "", "alias for --tag")
	return cmd
}

// --- init, bind, unbind, scan ---------------------------------------------

func (host Host) newShiftInit() *cobra.Command {
	var name, envName, workdir string
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Initialize a globally-unique Shift project in the directory and scan its stack",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := host.Open()
			if err != nil {
				return err
			}
			defer st.Close()
			dir := resolveCLIWorkDir(workdir)
			proj, err := shift.New(st.Store, st.SessionReader).InitProject(cmd.Context(), dir, name, envName)
			if err != nil {
				return err
			}
			if host.AfterBind != nil {
				host.AfterBind()
			}
			fmt.Printf("Initialized Shift project %s (%s) in %s\n", proj.Name, proj.ProjectShiftID, dir)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "globally unique Shift project name (defaults to directory name)")
	cmd.Flags().StringVar(&envName, "env", "", "deprecated (ignored)")
	cmd.Flags().StringVar(&workdir, "workdir", "", "repository directory")
	return cmd
}

func (host Host) newShiftBind() *cobra.Command {
	var workdir string
	cmd := &cobra.Command{
		Use:   "bind <project_name_or_id>",
		Short: "Bind current workspace directory (e.g. second clone or git worktree) to an existing Shift project",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := host.Open()
			if err != nil {
				return err
			}
			defer st.Close()
			dir := resolveCLIWorkDir(workdir)
			proj, err := shift.New(st.Store, st.SessionReader).BindExistingProject(cmd.Context(), dir, args[0])
			if err != nil {
				return err
			}
			if host.AfterBind != nil {
				host.AfterBind()
			}
			fmt.Printf("Bound %s -> Shift project %s (%s)\n", dir, proj.Name, proj.ProjectShiftID)
			return nil
		},
	}
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	return cmd
}

func (host Host) newShiftUnbind() *cobra.Command {
	var workdir string
	cmd := &cobra.Command{
		Use:   "unbind",
		Short: "Remove Shift anchor and binding for the workspace directory",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := host.Open()
			if err != nil {
				return err
			}
			defer st.Close()
			dir := resolveCLIWorkDir(workdir)
			if err := shift.New(st.Store, st.SessionReader).UnbindWorkDir(cmd.Context(), dir); err != nil {
				return err
			}
			fmt.Printf("Unbound Shift anchor from %s\n", dir)
			return nil
		},
	}
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	return cmd
}

func (host Host) newShiftScan() *cobra.Command {
	var workdir string
	cmd := &cobra.Command{
		Use:   "scan",
		Short: "Rescan workspace git info, monorepo modules, check commands and guidance docs",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := host.Open()
			if err != nil {
				return err
			}
			defer st.Close()
			dir := resolveCLIWorkDir(workdir)
			proj, prof, err := shift.New(st.Store, st.SessionReader).RefreshProfile(cmd.Context(), dir)
			if err != nil {
				return err
			}
			fmt.Printf("Scanned Shift project %s (%s): %d module(s), branch=%q\n",
				proj.Name, proj.ProjectShiftID, len(prof.Modules), prof.DefaultBranch)
			for _, m := range prof.Modules {
				fmt.Printf("  - %s (%s): %s\n", m.RelPath, m.Stack, strings.Join(m.CheckCommands, "; "))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	return cmd
}

// --- to & export & mcp ----------------------------------------------------

func (host Host) newShiftExport() *cobra.Command {
	var (
		sessionID  string
		format     string
		envName    string
		workdir    string
		projectRef string
	)
	cmd := &cobra.Command{
		Use:   "export",
		Short: "Export the redacted CodawayShiftContext prompt or JSON snapshot for any external Agent",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := host.Open()
			if err != nil {
				return err
			}
			defer st.Close()
			ctx := cmd.Context()
			proj, dir, err := ResolveProject(ctx, st.Store, projectRef, workdir)
			if err != nil {
				return err
			}
			eng := shift.New(st.Store, st.SessionReader)

			sid := strings.TrimSpace(sessionID)
			if sid == "" {
				sid = eng.LatestSessionID(ctx, proj.ProjectShiftID)
			}

			var handoff *shift.HandoffSnapshot
			var handoffText string
			if sid != "" {
				if snap, brief, hErr := eng.BuildHandoffSnapshot(ctx, sid, "", ""); hErr == nil {
					handoff = &snap
					handoffText = brief
				}
			}
			promptBrief := eng.BuildProjectContextBrief(ctx, dir, sid, envName, handoffText)

			if strings.EqualFold(strings.TrimSpace(format), "json") {
				repos, _ := st.ListProjectRepos(ctx, proj.ProjectShiftID)
				rules, _ := st.ListShiftRules(ctx, proj.ProjectShiftID, envName, true)
				decisions, _ := st.ListShiftDecisions(ctx, proj.ProjectShiftID, true)
				servers, _ := st.ListShiftServers(ctx, proj.ProjectShiftID, envName)
				creds, _ := st.ListShiftCredentialsMeta(ctx, proj.ProjectShiftID, envName)
				payload := map[string]any{
					"project":         proj,
					"profile":         shift.ParseProjectProfile(proj.ProfileJSON),
					"repos":           repos,
					"tag":             envName,
					"servers":         servers,
					"credential_keys": creds,
					"rules":           rules,
					"decisions":       decisions,
					"handoff":         handoff,
					"context_prompt":  promptBrief,
				}
				raw, mErr := json.MarshalIndent(payload, "", "  ")
				if mErr != nil {
					return mErr
				}
				fmt.Println(string(raw))
				return nil
			}
			fmt.Println(promptBrief)
			return nil
		},
	}
	cmd.Flags().StringVar(&sessionID, "session", "", "optional session ID for handoff summary")
	cmd.Flags().StringVar(&format, "format", "prompt", "output format: prompt or json")
	cmd.Flags().StringVar(&envName, "env", "", "target environment")
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

// --- repo -----------------------------------------------------------------

func (host Host) newShiftRepo() *cobra.Command {
	cmd := &cobra.Command{Use: "repo", Short: "Manage associated Git repositories for a Shift project"}
	cmd.AddCommand(host.newShiftRepoList(), host.newShiftRepoAdd(), host.newShiftRepoRemove(), host.newShiftRepoSetPrimary())
	return cmd
}

func (host Host) newShiftRepoList() *cobra.Command {
	var workdir, projectRef string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List repositories associated with a Shift project",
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
			repos, err := st.ListProjectRepos(ctx, proj.ProjectShiftID)
			if err != nil {
				return err
			}
			for _, r := range repos {
				prim := ""
				if r.IsPrimary {
					prim = " [PRIMARY]"
				}
				fmt.Printf("%s  %-16s%s  role=%-10s  %s\n", r.ID, r.Name, prim, r.Role, r.Path)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

func (host Host) newShiftRepoAdd() *cobra.Command {
	var workdir, projectRef, name, role string
	var primary bool
	cmd := &cobra.Command{
		Use:   "add <path>",
		Short: "Associate a Git repository path with a Shift project",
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
			repo, err := shift.New(st.Store, st.SessionReader).AddRepoToProject(ctx, proj.ProjectShiftID, args[0], name, role, primary)
			if err != nil {
				return err
			}
			fmt.Printf("Added repo %s (%s) [primary=%v] -> %s\n", repo.Name, repo.ID, repo.IsPrimary, repo.Path)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "display name for repo")
	cmd.Flags().StringVar(&role, "role", "", "role (e.g. backend, frontend, infra)")
	cmd.Flags().BoolVar(&primary, "primary", false, "mark as primary repository")
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

func (host Host) newShiftRepoRemove() *cobra.Command {
	var workdir, projectRef string
	cmd := &cobra.Command{
		Use:   "remove <repo_id>",
		Short: "Unlink a repository from a Shift project",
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
			return shift.New(st.Store, st.SessionReader).RemoveRepoFromProject(ctx, proj.ProjectShiftID, args[0])
		},
	}
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

func (host Host) newShiftRepoSetPrimary() *cobra.Command {
	var workdir, projectRef string
	cmd := &cobra.Command{
		Use:   "set-primary <repo_id>",
		Short: "Set a repository as primary for the Shift project",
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
			return shift.New(st.Store, st.SessionReader).SetPrimaryRepo(ctx, proj.ProjectShiftID, args[0])
		},
	}
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

// --- server ---------------------------------------------------------------

func (host Host) newShiftServer() *cobra.Command {
	cmd := &cobra.Command{Use: "server", Short: "Manage Shift deployment server metadata"}
	cmd.AddCommand(host.newShiftServerList(), host.newShiftServerAdd(), host.newShiftServerRemove())
	return cmd
}

func (host Host) newShiftServerList() *cobra.Command {
	var workdir, projectRef, tagFilter string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List Shift servers",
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
			servers, err := st.ListShiftServers(ctx, proj.ProjectShiftID, tagFilter)
			if err != nil {
				return err
			}
			for _, s := range servers {
				fmt.Printf("%-12s tag=%-6s [%s] approval=%v %s@%s:%d alias=%s deploy=%s service=%s\n",
					s.Name, s.Tag, s.Role, s.RequiresApproval, s.SSHUser, s.Host, s.Port, s.SSHAlias, s.DeployPath, s.ServiceName)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&tagFilter, "tag", "", "optional tag filter")
	cmd.Flags().StringVar(&tagFilter, "env", "", "alias for --tag")
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

func (cli Host) newShiftServerAdd() *cobra.Command {
	var (
		workdir, projectRef, tagFilter string
		name, host, user, alias        string
		role, deployPath, service      string
		notes                          string
		port                           int
		requiresApproval               bool
	)
	cmd := &cobra.Command{
		Use:   "add",
		Short: "Add or update a Shift server",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(name) == "" || strings.TrimSpace(host) == "" {
				return errors.New("--name and --host are required")
			}
			st, err := cli.Open()
			if err != nil {
				return err
			}
			defer st.Close()
			ctx := cmd.Context()
			proj, _, err := ResolveProject(ctx, st.Store, projectRef, workdir)
			if err != nil {
				return err
			}
			srv, err := st.UpsertShiftServer(ctx, store.ShiftServer{
				ProjectShiftID:   proj.ProjectShiftID,
				Tag:              tagFilter,
				Name:             name,
				Host:             host,
				Port:             port,
				SSHUser:          user,
				SSHAlias:         alias,
				Role:             role,
				DeployPath:       deployPath,
				ServiceName:      service,
				Notes:            notes,
				RequiresApproval: requiresApproval,
			})
			if err != nil {
				return err
			}
			fmt.Printf("Saved server %s (%s:%d)\n", srv.Name, srv.Host, srv.Port)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "logical server name (required)")
	cmd.Flags().StringVar(&host, "host", "", "hostname or IP (required)")
	cmd.Flags().IntVar(&port, "port", 22, "SSH port")
	cmd.Flags().StringVar(&user, "user", "", "SSH user")
	cmd.Flags().StringVar(&alias, "alias", "", "SSH config alias")
	cmd.Flags().StringVar(&role, "role", "app", "server role (app, db, gateway, ...)")
	cmd.Flags().StringVar(&deployPath, "deploy-path", "", "deployment path on server")
	cmd.Flags().StringVar(&service, "service", "", "systemd or docker service name")
	cmd.Flags().StringVar(&notes, "notes", "", "optional notes")
	cmd.Flags().StringVar(&tagFilter, "tag", "", "optional free-form tag (e.g. prod, staging)")
	cmd.Flags().StringVar(&tagFilter, "env", "", "alias for --tag")
	cmd.Flags().BoolVar(&requiresApproval, "approval", false, "require explicit approval before running pipelines against this server")
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

func (host Host) newShiftServerRemove() *cobra.Command {
	var workdir, projectRef, tagFilter string
	cmd := &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove a Shift server",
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
			if err := st.DeleteShiftServer(ctx, proj.ProjectShiftID, args[0]); err != nil {
				return err
			}
			fmt.Printf("Removed server %s\n", args[0])
			return nil
		},
	}
	cmd.Flags().StringVar(&tagFilter, "tag", "", "unused (kept for compatibility)")
	cmd.Flags().StringVar(&tagFilter, "env", "", "unused (kept for compatibility)")
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

// --- cred -----------------------------------------------------------------

func (host Host) newShiftCred() *cobra.Command {
	cmd := &cobra.Command{Use: "cred", Short: "Manage ChaCha20-Poly1305 encrypted Shift credentials"}
	cmd.AddCommand(host.newShiftCredList(), host.newShiftCredSet(), host.newShiftCredDelete())
	return cmd
}

func (host Host) newShiftCredList() *cobra.Command {
	var workdir, projectRef, tagFilter string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List credential keys and masked previews (plaintext secrets are never printed)",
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
			creds, err := st.ListShiftCredentialsMeta(ctx, proj.ProjectShiftID, tagFilter)
			if err != nil {
				return err
			}
			for _, c := range creds {
				fmt.Printf("%-24s tag=%-6s provider=%-10s policy=%-14s preview=%s [REDACTED]\n", c.KeyName, c.Tag, c.Provider, c.ExposePolicy, c.MaskedPreview)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&tagFilter, "tag", "", "optional tag filter")
	cmd.Flags().StringVar(&tagFilter, "env", "", "alias for --tag")
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

func (host Host) newShiftCredSet() *cobra.Command {
	var workdir, projectRef, tagFilter, valFlag, provider, policy string
	cmd := &cobra.Command{
		Use:   "set <key_name> [value]",
		Short: "Encrypt and store a secret credential in the Shift vault",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			val := valFlag
			if len(args) >= 2 && val == "" {
				val = args[1]
			}
			if val == "" {
				return errors.New("credential value is required (pass as 2nd argument or --value)")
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
			if err := st.SetShiftCredential(ctx, proj.ProjectShiftID, tagFilter, args[0], provider, policy, val); err != nil {
				return err
			}
			fmt.Printf("Stored encrypted credential %s (%s) preview=%s [REDACTED]\n", args[0], policy, store.MaskSecretPreview(val))
			return nil
		},
	}
	cmd.Flags().StringVar(&valFlag, "value", "", "secret plaintext value")
	cmd.Flags().StringVar(&provider, "provider", "", "provider tag (e.g. cloudflare, aws, ssh)")
	cmd.Flags().StringVar(&policy, "policy", "INJECT_ONLY", "exposure policy: INJECT_ONLY or AGENT_READABLE")
	cmd.Flags().StringVar(&tagFilter, "tag", "", "optional free-form tag")
	cmd.Flags().StringVar(&tagFilter, "env", "", "alias for --tag")
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

func (host Host) newShiftCredDelete() *cobra.Command {
	var workdir, projectRef, tagFilter string
	cmd := &cobra.Command{
		Use:   "delete <key_name>",
		Short: "Delete a credential from the Shift vault",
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
			if err := st.DeleteShiftCredential(ctx, proj.ProjectShiftID, tagFilter, args[0]); err != nil {
				return err
			}
			fmt.Printf("Deleted credential %s\n", args[0])
			return nil
		},
	}
	cmd.Flags().StringVar(&tagFilter, "tag", "", "optional tag")
	cmd.Flags().StringVar(&tagFilter, "env", "", "alias for --tag")
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

// --- rule -----------------------------------------------------------------

func (host Host) newShiftRule() *cobra.Command {
	cmd := &cobra.Command{Use: "rule", Short: "Manage Shift project rules and STRICT_BLOCK guardrails"}
	cmd.AddCommand(host.newShiftRuleList(), host.newShiftRuleAdd(), host.newShiftRuleRemove())
	return cmd
}

func (host Host) newShiftRuleList() *cobra.Command {
	var workdir, projectRef, tagFilter string
	var includeInactive bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List Shift rules",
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
			rules, err := st.ListShiftRules(ctx, proj.ProjectShiftID, tagFilter, !includeInactive)
			if err != nil {
				return err
			}
			for _, r := range rules {
				fmt.Printf("%s  [%s/%s] active=%v  %s", r.ID, r.Enforcement, r.Category, r.IsActive, r.RuleText)
				if r.TriggerPattern != "" {
					fmt.Printf("  (pattern: %s)", r.TriggerPattern)
				}
				fmt.Println()
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&includeInactive, "all", false, "include deactivated rules")
	cmd.Flags().StringVar(&tagFilter, "tag", "", "filter by tag")
	cmd.Flags().StringVar(&tagFilter, "env", "", "alias for --tag")
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

func (host Host) newShiftRuleAdd() *cobra.Command {
	var workdir, projectRef, tagFilter, category, enforcement, pattern string
	cmd := &cobra.Command{
		Use:   "add <rule_text>",
		Short: "Add an active project rule or STRICT_BLOCK guardrail",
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
			r, err := st.AddShiftRule(ctx, store.ShiftRule{
				ProjectShiftID: proj.ProjectShiftID,
				Tag:            tagFilter,
				Category:       shift.ParseRuleCategory(category),
				Enforcement:    shift.ParseRuleEnforcement(enforcement),
				TriggerPattern: pattern,
				RuleText:       args[0],
			})
			if err != nil {
				return err
			}
			fmt.Printf("Added rule %s [%s/%s]\n", r.ID, r.Enforcement, r.Category)
			return nil
		},
	}
	cmd.Flags().StringVar(&category, "category", "WORKFLOW", "category: CODE_STYLE, SECURITY, WORKFLOW, FORBIDDEN")
	cmd.Flags().StringVar(&enforcement, "enforcement", "ADVISORY", "enforcement: ADVISORY or STRICT_BLOCK")
	cmd.Flags().StringVar(&pattern, "pattern", "", "regex pattern for STRICT_BLOCK command enforcement")
	cmd.Flags().StringVar(&tagFilter, "tag", "", "optional tag scope")
	cmd.Flags().StringVar(&tagFilter, "env", "", "alias for --tag")
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

func (host Host) newShiftRuleRemove() *cobra.Command {
	var workdir, projectRef string
	cmd := &cobra.Command{
		Use:   "remove <rule_id>",
		Short: "Deactivate a Shift rule by ID",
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
			if err := st.DeactivateShiftRule(ctx, proj.ProjectShiftID, args[0]); err != nil {
				return err
			}
			fmt.Printf("Deactivated rule %s\n", args[0])
			return nil
		},
	}
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

// --- decision -------------------------------------------------------------

func (host Host) newShiftDecision() *cobra.Command {
	cmd := &cobra.Command{Use: "decision", Short: "Manage Shift architecture & engineering decisions"}
	cmd.AddCommand(host.newShiftDecisionList(), host.newShiftDecisionAdd())
	return cmd
}

func (host Host) newShiftDecisionList() *cobra.Command {
	var workdir, projectRef string
	var includeSuperseded bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List Shift decisions",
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
			decs, err := st.ListShiftDecisions(ctx, proj.ProjectShiftID, !includeSuperseded)
			if err != nil {
				return err
			}
			for _, d := range decs {
				fmt.Printf("%s  [%s] %s: %s (%s)\n", d.ID, d.Status, d.Topic, d.Choice, d.Rationale)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&includeSuperseded, "all", false, "include superseded decisions")
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

func (host Host) newShiftDecisionAdd() *cobra.Command {
	var workdir, projectRef, topic, choice, rationale, deprecates string
	cmd := &cobra.Command{
		Use:   "add",
		Short: "Record an architecture decision (optionally superseding a prior decision)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(topic) == "" || strings.TrimSpace(choice) == "" {
				return errors.New("--topic and --choice are required")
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
			d, err := st.RecordShiftDecision(ctx, store.ShiftDecision{
				ProjectShiftID: proj.ProjectShiftID,
				Topic:          topic,
				Choice:         choice,
				Rationale:      rationale,
			}, deprecates)
			if err != nil {
				return err
			}
			fmt.Printf("Recorded decision %s (%s: %s)\n", d.ID, d.Topic, d.Choice)
			return nil
		},
	}
	cmd.Flags().StringVar(&topic, "topic", "", "decision topic (required)")
	cmd.Flags().StringVar(&choice, "choice", "", "chosen option (required)")
	cmd.Flags().StringVar(&rationale, "rationale", "", "rationale behind choice")
	cmd.Flags().StringVar(&deprecates, "deprecates", "", "optional ID of prior decision to supersede")
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

// --- pipeline -------------------------------------------------------------

func (host Host) newShiftPipeline() *cobra.Command {
	cmd := &cobra.Command{Use: "pipeline", Short: "Manage and execute Shift deployment pipelines"}
	cmd.AddCommand(host.newShiftPipelineList(), host.newShiftPipelineAdd(), host.newShiftPipelineRun())
	return cmd
}

func (host Host) newShiftPipelineList() *cobra.Command {
	var workdir, projectRef, tagFilter string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List Shift pipelines",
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
			pipes, err := st.ListShiftPipelines(ctx, proj.ProjectShiftID, tagFilter)
			if err != nil {
				return err
			}
			for _, p := range pipes {
				fmt.Printf("%-16s tag=%-8s approval=%v %s\n", p.Name, p.Tag, p.RequiresApproval, p.Description)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&tagFilter, "tag", "", "optional tag filter")
	cmd.Flags().StringVar(&tagFilter, "env", "", "alias for --tag")
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

func (host Host) newShiftPipelineAdd() *cobra.Command {
	var workdir, projectRef, tagFilter, name, stepsJSON, paramsJSON, rollback, desc, serverName, repoID string
	var requiresApproval bool
	cmd := &cobra.Command{
		Use:   "add",
		Short: "Create or update a Shift pipeline",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(name) == "" || strings.TrimSpace(stepsJSON) == "" {
				return errors.New("--name and --steps JSON are required")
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
			p, err := st.UpsertShiftPipeline(ctx, store.ShiftPipeline{
				ProjectShiftID:   proj.ProjectShiftID,
				Tag:              tagFilter,
				Name:             name,
				Description:      desc,
				RepoID:           repoID,
				ServerName:       serverName,
				PreParamsSchema:  paramsJSON,
				OrderedSteps:     stepsJSON,
				RollbackCmd:      rollback,
				RequiresApproval: requiresApproval,
			})
			if err != nil {
				return err
			}
			fmt.Printf("Saved pipeline %s\n", p.Name)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "pipeline name (required)")
	cmd.Flags().StringVar(&stepsJSON, "steps", "", "JSON array of pipeline steps (required)")
	cmd.Flags().StringVar(&paramsJSON, "params", "[]", "JSON array of pre_params_schema")
	cmd.Flags().StringVar(&rollback, "rollback", "", "optional rollback shell command")
	cmd.Flags().StringVar(&desc, "desc", "", "description")
	cmd.Flags().StringVar(&serverName, "server", "", "target server name")
	cmd.Flags().StringVar(&repoID, "repo", "", "target repo ID")
	cmd.Flags().BoolVar(&requiresApproval, "approval", false, "require explicit approval")
	cmd.Flags().StringVar(&tagFilter, "tag", "", "optional free-form tag")
	cmd.Flags().StringVar(&tagFilter, "env", "", "alias for --tag")
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}

func (host Host) newShiftPipelineRun() *cobra.Command {
	var workdir, projectRef, tagFilter string
	var paramPairs []string
	var yes bool
	cmd := &cobra.Command{
		Use:   "run <pipeline_name>",
		Short: "Run a Shift pipeline with encrypted project credentials",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			params := make(map[string]string, len(paramPairs))
			for _, kv := range paramPairs {
				k, v, ok := strings.Cut(kv, "=")
				if !ok || strings.TrimSpace(k) == "" {
					return fmt.Errorf("invalid --param %q (expected key=value)", kv)
				}
				params[strings.TrimSpace(k)] = v
			}
			st, err := host.Open()
			if err != nil {
				return err
			}
			defer st.Close()
			ctx := cmd.Context()
			proj, dir, err := ResolveProject(ctx, st.Store, projectRef, workdir)
			if err != nil {
				return err
			}
			var approve shift.ApprovalFunc
			if yes {
				approve = func(title, renderedCmd string) error {
					fmt.Printf("[approved --yes] %s: %s\n", title, renderedCmd)
					return nil
				}
			}
			res, err := shift.RunPipeline(ctx, st.Store, proj.ProjectShiftID, tagFilter, args[0], dir, params, approve)
			for _, step := range res.Steps {
				fmt.Printf("[%s] %s (exit=%d)\n%s\n", step.Status, step.Title, step.ExitCode, strings.TrimSpace(step.Output))
			}
			if res.RolledBack {
				fmt.Printf("[ROLLED BACK]\n%s\n", strings.TrimSpace(res.RollbackOutput))
			}
			return err
		},
	}
	cmd.Flags().StringArrayVar(&paramPairs, "param", nil, "pipeline parameter as key=value (repeatable)")
	cmd.Flags().BoolVar(&yes, "yes", false, "approve guarded pipeline/server steps")
	cmd.Flags().StringVar(&tagFilter, "tag", "", "optional tag filter")
	cmd.Flags().StringVar(&tagFilter, "env", "", "alias for --tag")
	cmd.Flags().StringVar(&workdir, "workdir", "", "workspace directory")
	cmd.Flags().StringVar(&projectRef, "project", "", "Shift project ID or name")
	return cmd
}
