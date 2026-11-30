package shift

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/zl875136491/codecho-shift/store"
)

type ScopeRequest struct {
	Project string `json:"project,omitempty"`
	WorkDir string `json:"work_dir,omitempty"`
	EnvName string `json:"env_name,omitempty"`
}

type ProjectScope struct {
	Project store.ShiftProject
	Repo    store.ProjectRepo
	WorkDir string
	Tag     string
}

func (e *Engine) ResolveScope(ctx context.Context, req ScopeRequest) (ProjectScope, error) {
	var scope ProjectScope
	if strings.TrimSpace(req.WorkDir) != "" {
		if !filepath.IsAbs(req.WorkDir) {
			return scope, errors.New("Shift work_dir must be an absolute path")
		}
		scope.WorkDir = CanonicalWorkDir(req.WorkDir)
		if info, err := os.Stat(scope.WorkDir); err != nil || !info.IsDir() {
			return scope, fmt.Errorf("Shift work_dir is not a directory: %q", scope.WorkDir)
		}
		p, repo, bound, err := e.ResolveBoundProject(ctx, scope.WorkDir)
		if err != nil {
			return scope, err
		}
		if !bound {
			p, repo, bound, err = e.resolveLinkedCheckout(ctx, scope.WorkDir)
			if err != nil {
				return scope, err
			}
			if !bound {
				return scope, fmt.Errorf("Shift work_dir is unbound: %s", scope.WorkDir)
			}
		}
		scope.Project, scope.Repo = p, repo
	}
	if strings.TrimSpace(req.Project) != "" {
		p, found, err := e.LookupProject(ctx, req.Project)
		if err != nil {
			return scope, err
		}
		if !found {
			return scope, fmt.Errorf("Shift project not found: %q", req.Project)
		}
		if scope.Project.ProjectShiftID != "" && p.ProjectShiftID != scope.Project.ProjectShiftID {
			return scope, errors.New("Shift project and work_dir refer to different projects")
		}
		scope.Project = p
	}
	if scope.Project.ProjectShiftID == "" {
		return scope, errors.New("Shift requires a bound work_dir or an explicit project")
	}
	scope.Tag = strings.TrimSpace(req.EnvName)
	if scope.Tag == "" {
		scope.Tag = strings.TrimSpace(scope.Project.DefaultEnv)
	}
	return scope, nil
}

// A Git-linked worktree can inherit a binding by its actual shared Git
// directory. A sibling clone or unrelated unbound path cannot.
func (e *Engine) resolveLinkedCheckout(ctx context.Context, dir string) (store.ShiftProject, store.ProjectRepo, bool, error) {
	here := checkoutAt(ctx, dir, "")
	if here.Family == "" {
		return store.ShiftProject{}, store.ProjectRepo{}, false, nil
	}
	repos, err := e.store.ListAllProjectRepos(ctx)
	if err != nil {
		return store.ShiftProject{}, store.ProjectRepo{}, false, err
	}
	var selected store.ProjectRepo
	for _, repo := range repos {
		if repoFamilyAt(ctx, repo.Path) != here.Family {
			continue
		}
		if selected.ProjectShiftID != "" && selected.ProjectShiftID != repo.ProjectShiftID {
			return store.ShiftProject{}, store.ProjectRepo{}, false, errors.New("worktree matches repositories in multiple Shift projects; bind it explicitly")
		}
		if selected.ID == "" || repo.IsPrimary {
			selected = repo
		}
	}
	if selected.ID == "" {
		return store.ShiftProject{}, store.ProjectRepo{}, false, nil
	}
	p, found, err := e.store.GetShiftProject(ctx, selected.ProjectShiftID)
	return p, selected, found, err
}

type ReadRequest struct {
	ScopeRequest
	WorkItemID string `json:"work_item_id,omitempty"`
	HandoffID  string `json:"handoff_id,omitempty"`
}

type RuleExcerpt struct {
	ID       string `json:"id"`
	Tag      string `json:"tag,omitempty"`
	Category string `json:"category"`
	Rule     string `json:"rule"`
	Pattern  string `json:"trigger_pattern,omitempty"`
}

type SkillExcerpt struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Tag            string   `json:"tag,omitempty"`
	Tags           []string `json:"tags,omitempty"`
	Description    string   `json:"description,omitempty"`
	TriggerPattern string   `json:"trigger_pattern,omitempty"`
}

type WorkCandidate struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type Bootstrap struct {
	ProjectID   string                 `json:"project_id"`
	ProjectName string                 `json:"project"`
	Tag         string                 `json:"tag,omitempty"`
	Checkout    store.CheckoutSnapshot `json:"checkout,omitempty"`
	HardRules   []RuleExcerpt          `json:"hard_rules"`
	Skills      []SkillExcerpt         `json:"skills,omitempty"`
	Modules     []ModuleProfile        `json:"modules,omitempty"`
	Selection   string                 `json:"selection"`
	Candidates  []WorkCandidate        `json:"candidates,omitempty"`
	MoreWork    bool                   `json:"more_work_items,omitempty"`
	WorkItem    *store.WorkItem        `json:"work_item,omitempty"`
	Handoff     *store.Handoff         `json:"handoff,omitempty"`
	Comparison  *CheckoutComparison    `json:"checkout_comparison,omitempty"`
}

func (e *Engine) Bootstrap(ctx context.Context, req ReadRequest) (Bootstrap, error) {
	scope, err := e.ResolveScope(ctx, req.ScopeRequest)
	if err != nil {
		return Bootstrap{}, err
	}
	view, err := e.bootstrap(ctx, scope, req.WorkItemID, req.HandoffID)
	view.Checkout = visibleCheckout(view.Checkout)
	return view, err
}

func (e *Engine) bootstrap(ctx context.Context, scope ProjectScope, workID, handoffID string) (Bootstrap, error) {
	projectID := scope.Project.ProjectShiftID
	view := Bootstrap{
		ProjectID: projectID, ProjectName: scope.Project.Name, Tag: scope.Tag, Selection: "none",
		Checkout: checkoutAt(ctx, scope.WorkDir, scope.Repo.ID), HardRules: []RuleExcerpt{},
	}
	rules, err := e.store.ListShiftRules(ctx, projectID, scope.Tag, true)
	if err != nil {
		return view, err
	}
	for _, r := range rules {
		if strings.EqualFold(r.Enforcement, "STRICT_BLOCK") {
			view.HardRules = append(view.HardRules, RuleExcerpt{ID: r.ID, Tag: r.Tag, Category: r.Category, Rule: r.RuleText, Pattern: r.TriggerPattern})
		}
	}
	view.Modules = bootstrapModules(scope)
	if skills, skErr := e.store.ListShiftSkills(ctx, projectID, "", true); skErr == nil {
		for _, sk := range skills {
			view.Skills = append(view.Skills, SkillExcerpt{
				ID:             sk.ID,
				Name:           sk.Name,
				Tag:            sk.Tag,
				Tags:           sk.Tags,
				Description:    sk.Description,
				TriggerPattern: sk.TriggerPattern,
			})
		}
	}
	var selected store.Handoff
	if handoffID != "" {
		selected, err = e.store.Handoff(ctx, projectID, handoffID)
		if err != nil {
			return view, err
		}
		if workID != "" && selected.WorkItemID != workID {
			return view, errors.New("handoff does not belong to the selected work item")
		}
		workID = selected.WorkItemID
	}
	if workID == "" {
		var candidates []store.WorkItem
		const candidateLimit = 6
		if scope.WorkDir == "" {
			candidates, err = e.store.ListWorkItems(ctx, projectID, true, candidateLimit+1)
		} else {
			candidates, err = e.store.WorkCandidates(ctx, projectID, scope.Repo.ID, view.Checkout.Family, candidateLimit+1)
		}
		if err != nil {
			return view, err
		}
		switch {
		case len(candidates) == 1 && scope.WorkDir != "":
			workID = candidates[0].ID
			view.Selection = "only_open_work_in_repository"
		case len(candidates) > 0:
			view.Selection = "choose_work_item"
			view.MoreWork = len(candidates) > candidateLimit
			for _, w := range candidates[:min(candidateLimit, len(candidates))] {
				view.Candidates = append(view.Candidates, WorkCandidate{w.ID, w.Title})
			}
		}
	}
	if workID == "" {
		return view, nil
	}
	work, err := e.store.WorkItem(ctx, projectID, workID)
	if err != nil {
		return view, err
	}
	view.WorkItem = &work
	if view.Selection == "none" {
		view.Selection = "explicit"
	}
	if selected.ID == "" {
		selected, err = e.store.LatestHandoff(ctx, projectID, workID)
		if err != nil {
			return view, err
		}
	}
	if selected.ID != "" {
		comparison := compareCheckout(ctx, selected.Checkout, view.Checkout)
		view.Comparison = &comparison
		if view.Selection != "explicit" {
			selected = compactHandoff(selected)
		} else {
			selected.Checkout = visibleCheckout(selected.Checkout)
		}
		view.Handoff = &selected
	}
	return view, nil
}

func visibleCheckout(checkout store.CheckoutSnapshot) store.CheckoutSnapshot {
	checkout.Family = ""
	checkout.Files = append([]store.HandoffFile(nil), checkout.Files...)
	for i := range checkout.Files {
		checkout.Files[i].Digest, checkout.Files[i].Index = "", ""
	}
	return checkout
}

func compactHandoff(h store.Handoff) store.Handoff {
	h.Summary = clip(h.Summary, 320)
	h.Completed, h.Notes, h.Evidence = nil, nil, nil
	h.NextSteps = compactEntries(h.NextSteps, 2)
	h.Blockers = compactEntries(h.Blockers, 1)
	if len(h.Verification) != 0 {
		v := h.Verification[len(h.Verification)-1]
		v.Command, v.Summary = clip(v.Command, 160), clip(v.Summary, 160)
		h.Verification = []store.WorkVerification{v}
	}
	h.Checkout = visibleCheckout(h.Checkout)
	h.Checkout.Files = nil
	return h
}

func compactEntries(values []string, limit int) []string {
	var result []string
	for _, value := range values[:min(limit, len(values))] {
		result = append(result, clip(value, 180))
	}
	return result
}

func bootstrapModules(scope ProjectScope) []ModuleProfile {
	profile := ParseProjectProfile(scope.Project.ProfileJSON)
	const maxModules = 5
	var entries []ModuleProfile
	for _, m := range profile.Modules[:min(len(profile.Modules), maxModules)] {
		m.CheckCommands = m.CheckCommands[:min(len(m.CheckCommands), 1)]
		entries = append(entries, m)
	}
	return entries
}

func (e *Engine) CreateWork(ctx context.Context, req ScopeRequest, title, objective string) (store.WorkItem, error) {
	scope, err := e.ResolveScope(ctx, req)
	if err != nil {
		return store.WorkItem{}, err
	}
	title, objective = strings.TrimSpace(title), strings.TrimSpace(objective)
	if title == "" || len(title) > 200 || len(objective) > 1600 {
		return store.WorkItem{}, errors.New("work needs a title (at most 200 bytes) and an objective of at most 1600 bytes")
	}
	checkout := checkoutAt(ctx, scope.WorkDir, scope.Repo.ID)
	return e.store.CreateWorkItem(ctx, store.WorkItem{ProjectID: scope.Project.ProjectShiftID, RepoID: scope.Repo.ID,
		RepoFamily: checkout.Family, Title: title, Objective: objective})
}

func (e *Engine) CloseWork(ctx context.Context, req ScopeRequest, workID string) (store.WorkItem, error) {
	scope, err := e.ResolveScope(ctx, req)
	if err != nil {
		return store.WorkItem{}, err
	}
	return e.store.CloseWorkItem(ctx, scope.Project.ProjectShiftID, workID)
}

type PublishRequest struct {
	ScopeRequest
	WorkItemID   string                   `json:"work_item_id"`
	PreviousID   string                   `json:"previous_id,omitempty"`
	Author       string                   `json:"author,omitempty"`
	SessionID    string                   `json:"-"`
	Summary      string                   `json:"summary"`
	Completed    []string                 `json:"completed,omitempty"`
	Notes        []string                 `json:"notes,omitempty"`
	NextSteps    []string                 `json:"next_steps,omitempty"`
	Blockers     []string                 `json:"blockers,omitempty"`
	Evidence     []string                 `json:"evidence,omitempty"`
	Verification []store.WorkVerification `json:"verification,omitempty"`
}

func (e *Engine) Publish(ctx context.Context, req PublishRequest) (store.Handoff, error) {
	scope, err := e.ResolveScope(ctx, req.ScopeRequest)
	if err != nil {
		return store.Handoff{}, err
	}
	req.Summary = strings.TrimSpace(req.Summary)
	if req.WorkItemID == "" || req.Summary == "" || len(req.Summary) > 1000 || len(req.Author) > 120 {
		return store.Handoff{}, errors.New("handoff requires work_item_id and summary (at most 1000 bytes)")
	}
	for _, list := range [][]string{req.Completed, req.Notes, req.NextSteps, req.Blockers, req.Evidence} {
		if len(list) > 8 {
			return store.Handoff{}, errors.New("handoff supports up to eight entries per list")
		}
		for _, entry := range list {
			if len(entry) > 500 {
				return store.Handoff{}, errors.New("handoff list entries are limited to 500 bytes")
			}
		}
	}
	if len(req.Verification) > 6 {
		return store.Handoff{}, errors.New("handoff supports up to six verification entries")
	}
	for _, v := range req.Verification {
		if strings.TrimSpace(v.Command) == "" || len(v.Command) > 300 || len(v.Summary) > 500 {
			return store.Handoff{}, errors.New("verification requires a concise command and summary")
		}
		switch v.Status {
		case "passed", "failed", "not_run":
		default:
			return store.Handoff{}, errors.New("verification status must be passed, failed, or not_run")
		}
	}
	c := checkoutAt(ctx, scope.WorkDir, scope.Repo.ID)
	rootScope, err := e.ResolveScope(ctx, ScopeRequest{Project: scope.Project.ProjectShiftID, WorkDir: c.Root})
	if err != nil {
		return store.Handoff{}, err
	}
	if c.Root == "" || rootScope.WorkDir == "" {
		return store.Handoff{}, errors.New("publishing a handoff requires work_dir")
	}
	c.RepoID = rootScope.Repo.ID
	c, err = collectCheckout(ctx, c)
	if err != nil {
		return store.Handoff{}, err
	}
	saved, err := e.store.PublishHandoff(ctx, scope.Project.ProjectShiftID, store.Handoff{
		WorkItemID: req.WorkItemID, PreviousID: req.PreviousID, Author: req.Author, SessionID: req.SessionID,
		Summary: req.Summary, Completed: req.Completed, Notes: req.Notes, NextSteps: req.NextSteps,
		Blockers: req.Blockers, Evidence: req.Evidence, Verification: req.Verification, Checkout: c,
	})
	saved.Checkout = visibleCheckout(saved.Checkout)
	return saved, err
}

// CompareHandoffToCheckout loads handoffID inside projectID and, when compareWorkDir
// is non-empty, compares its recorded snapshot against that local checkout.
// Returned checkout metadata always omits internal hashes and staging digests.
func (e *Engine) CompareHandoffToCheckout(ctx context.Context, projectID, handoffID, compareWorkDir string) (store.Handoff, *CheckoutComparison, error) {
	if e == nil || e.store == nil {
		return store.Handoff{}, nil, errors.New("shift: store unavailable")
	}
	h, err := e.store.Handoff(ctx, projectID, handoffID)
	if err != nil {
		return store.Handoff{}, nil, err
	}
	var comparison *CheckoutComparison
	if dir := strings.TrimSpace(compareWorkDir); dir != "" {
		canon := CanonicalWorkDir(dir)
		current := checkoutAt(ctx, canon, "")
		comp := compareCheckout(ctx, h.Checkout, current)
		comparison = &comp
	}
	h.Checkout = visibleCheckout(h.Checkout)
	return h, comparison, nil
}
