package shift

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zl875136491/codecho-shift/searchindex"
	"github.com/zl875136491/codecho-shift/store"
)

type SearchRequest struct {
	ReadRequest
	Intent      string   `json:"intent,omitempty"`
	Queries     []string `json:"queries,omitempty"`
	Kinds       []string `json:"kinds,omitempty"`
	MaxResults  int      `json:"max_results,omitempty"`
	BudgetBytes int      `json:"budget_bytes,omitempty"`
}

type SearchResult struct {
	Bootstrap Bootstrap           `json:"bootstrap"`
	Hits      []searchindex.Entry `json:"hits"`
	Truncated bool                `json:"truncated,omitempty"`
}

var contextIndexes searchindex.Cache

var searchKinds = []string{"repository", "module", "document", "rule", "decision", "pipeline", "server", "skill", "work_item", "handoff", "capability"}

func (e *Engine) Search(ctx context.Context, req SearchRequest) (SearchResult, error) {
	if len(req.Queries) > 8 || len(req.Intent) > 600 || len(req.Kinds) > len(searchKinds) {
		return SearchResult{}, errors.New("search accepts up to eight queries and 600 bytes of intent")
	}
	queries := make([]string, 0, len(req.Queries)+1)
	for _, query := range append(slices.Clone(req.Queries), req.Intent) {
		query = strings.TrimSpace(query)
		if len(query) > 600 {
			return SearchResult{}, errors.New("a search query must not exceed 600 bytes")
		}
		if query != "" && !slices.Contains(queries, query) {
			queries = append(queries, query)
		}
	}
	if len(queries) == 0 && req.WorkItemID == "" && req.HandoffID == "" {
		return SearchResult{}, errors.New("search needs intent, queries, or an explicit work item or handoff")
	}
	kinds := make(map[string]bool, len(req.Kinds))
	for _, kind := range req.Kinds {
		if !slices.Contains(searchKinds, kind) {
			return SearchResult{}, fmt.Errorf("unknown search kind %q", kind)
		}
		kinds[kind] = true
	}
	scope, err := e.ResolveScope(ctx, req.ScopeRequest)
	if err != nil {
		return SearchResult{}, err
	}
	brief, err := e.bootstrap(ctx, scope, req.WorkItemID, req.HandoffID)
	result := SearchResult{Bootstrap: brief, Hits: []searchindex.Entry{}}
	result.Bootstrap.Checkout = visibleCheckout(brief.Checkout)
	if err != nil || len(queries) == 0 {
		return result, err
	}
	entries, err := e.searchEntries(ctx, scope, brief.Checkout, kinds)
	if err != nil {
		return result, err
	}
	budget := req.BudgetBytes
	if budget == 0 {
		budget = 4600
	}
	budget = min(max(budget, 2), 16000)
	limit := req.MaxResults
	if limit == 0 {
		limit = 8
	}
	limit = min(max(limit, 1), 20)
	hits := contextIndexes.Get(entries).Search(queries, kinds, limit+1)
	result.Truncated = len(hits) > limit
	entriesByID := make(map[string]searchindex.Entry, len(entries))
	for _, entry := range entries {
		entriesByID[entry.ID] = entry
	}
	available := budget - 2
	for _, hit := range hits[:min(limit, len(hits))] {
		if hit.Kind == "document" {
			hit.Line, hit.Text = documentExcerpt(hit.Text, queries)
		}
		for _, id := range hit.Related[:min(len(hit.Related), 2)] {
			if neighbor, ok := entriesByID[id]; ok {
				hit.Neighbors = append(hit.Neighbors, searchindex.Reference{ID: neighbor.ID, Kind: neighbor.Kind,
					Title: neighbor.Title, Source: neighbor.Source})
			}
		}
		fitted, shortened, ok := fitHit(hit, available)
		result.Truncated = result.Truncated || shortened || !ok
		if ok {
			raw, _ := json.Marshal(fitted)
			available -= len(raw) + 1
			result.Hits = append(result.Hits, fitted)
		}
	}
	return result, nil
}

func fitHit(hit searchindex.Entry, available int) (searchindex.Entry, bool, bool) {
	const maxExcerpt = 800
	original := hit.Text
	neighbors := len(hit.Neighbors)
	hit.Text = clip(original, maxExcerpt)
	for {
		raw, _ := json.Marshal(hit)
		if len(raw) <= available {
			return hit, hit.Text != original || len(hit.Neighbors) != neighbors, true
		}
		if len(hit.Neighbors) > 0 && len(raw) > available && len(hit.Text) <= 120 {
			hit.Neighbors = hit.Neighbors[:len(hit.Neighbors)-1]
			continue
		}
		if hit.Text == "" {
			return hit, true, false
		}
		hit.Text = clip(hit.Text, max(0, len(hit.Text)-max(1, len(raw)-available)))
	}
}

func documentExcerpt(text string, queries []string) (int, string) {
	lines := strings.Split(text, "\n")
	bestLine, bestScore := 0, 0
	for i, line := range lines {
		lower := strings.ToLower(line)
		var score int
		for _, query := range queries {
			q := strings.ToLower(query)
			if strings.Contains(lower, q) {
				score += 5
			}
			for _, term := range strings.Fields(q) {
				if utf8.RuneCountInString(term) >= 2 && strings.Contains(lower, term) {
					score++
				}
			}
		}
		if score > bestScore {
			bestLine, bestScore = i, score
		}
	}
	return bestLine + 1, strings.Join(lines[bestLine:min(len(lines), bestLine+5)], "\n")
}

func clip(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}

func (e *Engine) searchEntries(ctx context.Context, scope ProjectScope, current store.CheckoutSnapshot, kinds map[string]bool) ([]searchindex.Entry, error) {
	id := scope.Project.ProjectShiftID
	var entries []searchindex.Entry
	add := func(kind, key, trust, title, text, source, aliases string, related ...string) {
		if len(kinds) == 0 || kinds[kind] ||
			kind == "repository" && (kinds["document"] || kinds["pipeline"]) ||
			kind == "server" && kinds["pipeline"] ||
			kind == "work_item" && kinds["handoff"] {
			entries = append(entries, searchindex.Entry{ID: key, Kind: kind, Authority: trust, Title: title,
				Text: strings.TrimSpace(text), Source: source, Aliases: aliases, Related: related})
		}
	}
	repos, err := e.store.ListProjectRepos(ctx, id)
	if err != nil {
		return nil, err
	}
	workspacePaths := make(map[string]bool)
	for _, repo := range repos {
		add("repository", repo.ID, "observed", repo.Name, repo.Role+" "+repo.Path, repo.Path, repo.Name)
		if len(kinds) == 0 || kinds["document"] {
			docRoot := repo.Path
			if current.Root != "" && repo.ID == current.RepoID {
				docRoot = current.Root
			} else if current.Family != "" && repoFamilyAt(ctx, repo.Path) == current.Family {
				// Keep metadata for other worktrees but only read docs from
				// the requested checkout of this repository.
				continue
			}
			if !workspacePaths[docRoot] {
				workspacePaths[docRoot] = true
				for _, doc := range projectDocuments(ctx, docRoot) {
					related := []string{repo.ID}
					add("document", "doc:"+repo.ID+":"+doc.path, "reference", doc.title, doc.text,
						filepath.Join(docRoot, doc.path), doc.path, related...)
				}
			}
		}
	}
	for _, module := range ParseProjectProfile(scope.Project.ProfileJSON).Modules {
		source := "profile:" + id + ":" + module.RelPath
		add("module", source, "observed", module.Name, module.Stack+"; checks: "+strings.Join(module.CheckCommands, "; "),
			source, module.RelPath+" "+module.Stack+" test check 校验 验证 模块")
	}
	rules, err := e.store.ListShiftRules(ctx, id, scope.Tag, true)
	if err != nil {
		return nil, err
	}
	for _, rule := range rules {
		add("rule", rule.ID, "policy", rule.Category+" "+rule.Enforcement, rule.RuleText, "shift:rule:"+rule.ID,
			rule.Tag+" "+rule.TriggerPattern+" 规则 规约 guardrail")
	}
	decisions, err := e.store.ListShiftDecisions(ctx, id, true)
	if err != nil {
		return nil, err
	}
	for _, d := range decisions {
		add("decision", d.ID, "approved", d.Topic, d.Choice+" "+d.Rationale, "shift:decision:"+d.ID, "ADR 架构 决策")
	}
	pipelines, err := e.store.ListShiftPipelines(ctx, id, scope.Tag)
	if err != nil {
		return nil, err
	}
	servers, err := e.store.ListShiftServers(ctx, id, scope.Tag)
	if err != nil {
		return nil, err
	}
	serverID := make(map[string]string, len(servers))
	for _, s := range servers {
		serverID[s.Name] = s.ID
		add("server", s.ID, "observed", s.Name, fmt.Sprintf("%s %s %s; approval=%t", s.Role, s.ServiceName, s.DeployPath, s.RequiresApproval),
			"shift:server:"+s.ID, s.Tag+" "+s.Role+" "+s.Host+" 部署 服务")
	}
	for _, p := range pipelines {
		var related []string
		for _, ref := range []string{p.RepoID, serverID[p.ServerName]} {
			if ref != "" {
				related = append(related, ref)
			}
		}
		add("pipeline", p.ID, "observed", p.Name, fmt.Sprintf("%s; tag=%s; approval=%t", p.Description, p.Tag, p.RequiresApproval),
			"shift:pipeline:"+p.ID, p.ServerName+" pipeline 流水线 部署", related...)
	}
	skills, err := e.store.ListShiftSkills(ctx, id, "", true)
	if err != nil {
		return nil, err
	}
	for _, sk := range skills {
		body := strings.TrimSpace(strings.Join([]string{sk.Description, sk.TriggerPattern, sk.Content}, "\n"))
		add("skill", sk.ID, "policy", sk.Name, body, "shift:skill:"+sk.ID,
			sk.Tag+" "+strings.Join(sk.Tags, " ")+" "+sk.TriggerPattern+" skill 技能")
	}
	work, err := e.store.ListWorkItems(ctx, id, false, 1000)
	if err != nil {
		return nil, err
	}
	for _, w := range work {
		add("work_item", w.ID, "working", w.Title, w.Status+" "+w.Objective, "shift:work:"+w.ID, "任务 work item")
	}
	handoffs, err := e.store.ListHandoffs(ctx, id, 1000)
	if err != nil {
		return nil, err
	}
	for _, h := range handoffs {
		var content []string
		content = append(content, h.Summary)
		for _, values := range [][]string{h.Completed, h.Notes, h.NextSteps, h.Blockers, h.Evidence} {
			content = append(content, values...)
		}
		add("handoff", h.ID, "working", "Handoff: "+clip(h.Summary, 120), strings.Join(content, "\n"), "shift:handoff:"+h.ID,
			h.Author+" "+h.Checkout.Branch+" "+h.WorkItemID+" 交接 接力", h.WorkItemID)
	}
	for _, c := range capabilities {
		description := c.description
		if c.cli != "" {
			description += " CLI: " + c.cli
		}
		add("capability", c.tool, "reference", c.tool, description, "mcp:"+c.tool, c.aliases)
	}
	return entries, nil
}

type capability struct{ tool, description, cli, aliases string }

var capabilities = []capability{
	{"shift_bootstrap", "Read project binding, hard rules and the selected handoff.", "codecho shift brief", "启动 摘要 接手"},
	{"shift_search_context", "Batch search with project scope; no execution.", "codecho shift search", "查询 检索 搜索"},
	{"shift_create_work_item", "Create a task with a stable cross-agent ID.", "codecho shift work create", "任务 工作"},
	{"shift_publish_handoff", "Publish a handoff with verification and a checkout snapshot; pass previous_id for a successor.", "codecho shift handoff publish", "写回 交接 接力"},
	{"shift_close_work_item", "Close a work item so it stops appearing as a current candidate.", "codecho shift work close", "任务 完成"},
	{"shift_add_rule", "Record a formal user-approved project rule.", "codecho shift rule add", "规则 规约 红线"},
	{"shift_record_decision", "Record a formal architecture decision; deprecates_id supersedes the named ADR.", "codecho shift decision add", "架构 ADR 决策"},
	{"shift_get_pipeline", "Inspect a registered pipeline and its approval requirements.", "codecho shift pipeline list", "流水线 查询 审批"},
	{"shift_run_pipeline", "Execute a named pipeline; guarded execution requires authorization.", "codecho shift pipeline run", "流水线 部署 回滚"},
	{"shift_get_infra", "Read servers and masked credential metadata for the chosen scope.", "codecho shift server list", "基础设施 凭据 服务器"},
	{"shift_upsert_infra", "Register or update a project's server metadata.", "codecho shift server add", "基础设施 服务器 资产"},
	{"shift_upsert_step", "Upsert a Worker session progress step by step_id. Use a work item and handoff for cross-agent task continuity.", "", "任务会话 步骤 进度"},
	{"shift_run_with_env", "Use scoped credentials for an authorized command; rule checks apply. No general CLI equivalent.", "", "凭据 密钥 命令"},
	{"shift_list_skills", "List, search, or fetch full content of Shift project skills.", "codecho shift skill list", "skill 技能 检索"},
	{"shift_upsert_skill", "Create or update a reusable Shift project skill.", "codecho shift skill add", "skill 技能 新增 修改"},
	{"shift_delete_skill", "Delete a Shift project skill by ID or name.", "codecho shift skill delete", "skill 技能 删除"},
	{"shift_refresh_profile", "Refresh module and repository facts after layout changes.", "codecho shift scan", "扫描 模块 验证"},
}

type projectDocument struct{ path, title, text string }

// Only index small, tracked engineering Markdown files from this checkout.
func projectDocuments(ctx context.Context, dir string) []projectDocument {
	if dir == "" {
		return nil
	}
	paths, err := localGit(ctx, dir, "ls-files", "-z", "--", "README.md", "README_EN.md", "AGENTS.md", "CLAUDE.md", "docs")
	if err != nil {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	const maxDocs = 24
	const maxBytes = 8 << 10
	var result []projectDocument
	for path := range bytes.SplitSeq(paths, []byte{0}) {
		if len(result) == maxDocs {
			break
		}
		name := string(path)
		if !fs.ValidPath(name) || !strings.EqualFold(filepath.Ext(name), ".md") || strings.Contains(name, "/.") {
			continue
		}
		info, err := root.Lstat(name)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		f, err := root.Open(name)
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(f, maxBytes))
		f.Close()
		if err == nil && len(data) != 0 && !bytes.ContainsRune(data, 0) {
			result = append(result, projectDocument{name, filepath.Base(name), strings.ToValidUTF8(string(data), "")})
		}
	}
	return result
}
