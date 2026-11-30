// Package mcp implements Shift tools independently of their RPC transport.
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zl875136491/codecho-shift"
	"github.com/zl875136491/codecho-shift/store"
)

const (
	ToolShiftGetContext     = "shift_get_context"
	ToolShiftGetInfra       = "shift_get_infra"
	ToolShiftUpsertInfra    = "shift_upsert_infra"
	ToolShiftAddRule        = "shift_add_rule"
	ToolShiftRecordDecision = "shift_record_decision"
	ToolShiftUpsertStep     = "shift_upsert_step"
	ToolShiftGetPipeline    = "shift_get_pipeline"
	ToolShiftRunPipeline    = "shift_run_pipeline"
	ToolShiftRunWithEnv     = "shift_run_with_env"
	ToolShiftHandoffExport  = "shift_handoff_export"
	ToolShiftRefreshProfile = "shift_refresh_profile"
	ToolShiftListSkills     = "shift_list_skills"
	ToolShiftUpsertSkill    = "shift_upsert_skill"
	ToolShiftDeleteSkill    = "shift_delete_skill"
)

// Scope selects a project and session for a Shift tool call.
type Scope struct {
	WorkDir        string
	ProjectShiftID string
	SessionID      string
	EnvName        string
}

func IsTool(name string) bool {
	base := ToolBaseName(name)
	switch base {
	case ToolShiftBootstrap, ToolShiftSearchContext, ToolShiftCreateWork, ToolShiftPublish, ToolShiftCloseWork,
		ToolShiftGetContext,
		ToolShiftGetInfra,
		ToolShiftUpsertInfra,
		ToolShiftAddRule,
		ToolShiftRecordDecision,
		ToolShiftUpsertStep,
		ToolShiftGetPipeline,
		ToolShiftRunPipeline,
		ToolShiftRunWithEnv,
		ToolShiftHandoffExport,
		ToolShiftRefreshProfile,
		ToolShiftListSkills,
		ToolShiftUpsertSkill,
		ToolShiftDeleteSkill:
		return true
	}
	return false
}

func ToolBaseName(name string) string {
	trimmed := strings.TrimSpace(name)
	for _, prefix := range []string{
		"mcp__codecho-shift__",
		"mcp_codecho-shift_",
		"mcp__codecho__",
		"mcp_codecho_",
		"codecho-shift.",
		"codecho.",
		"codecho-shift:",
		"codecho:",
		"codecho-shift/",
		"codecho/",
	} {
		trimmed = strings.TrimPrefix(trimmed, prefix)
	}
	return trimmed
}

// ToolDefinitions advertises the new read path. Legacy full-context and
// session export calls remain routable for existing integrations.
func ToolDefinitions() []map[string]any {
	defs := append(workToolDefinitions(), []map[string]any{
		{
			"name":        ToolShiftGetInfra,
			"description": "获取指定环境下注册的服务器资产清单、非敏感环境变量与可用加密凭证键名索引（绝不返回 INJECT_ONLY 明文凭证）。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"env_name": map[string]any{"type": "string", "description": "环境名称，默认项目 default_env"},
				},
			},
		},
		{
			"name":        ToolShiftUpsertInfra,
			"description": "补充或更新当前项目的环境与服务器资产元信息（如部署路径、SSH 别名、服务名称或非敏感环境配置模板），供所有后续 Agent 共享。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"env_name":     map[string]any{"type": "string", "description": "环境名称 (dev/test/prod)"},
					"server_name":  map[string]any{"type": "string", "description": "可选：服务器逻辑名"},
					"host":         map[string]any{"type": "string", "description": "可选：主机 IP 或域名"},
					"port":         map[string]any{"type": "integer", "description": "可选：SSH 端口，默认 22"},
					"ssh_user":     map[string]any{"type": "string", "description": "可选：SSH 用户名"},
					"ssh_alias":    map[string]any{"type": "string", "description": "可选：~/.ssh/config 别名"},
					"role":         map[string]any{"type": "string", "description": "可选：app | db | proxy | build_runner"},
					"deploy_path":  map[string]any{"type": "string", "description": "可选：服务部署目录"},
					"service_name": map[string]any{"type": "string", "description": "可选：systemd / docker 服务名"},
					"notes":        map[string]any{"type": "string", "description": "可选：补充运维备注"},
					"env_vars":     map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "可选：非敏感环境变量模板键值对"},
				},
				"required": []string{"env_name"},
			},
		},
		{
			"name":        ToolShiftAddRule,
			"description": "将用户口头要求的编程规范、工作流禁忌或安全红线固化存入项目 Shift 规则库。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"category":        map[string]any{"type": "string", "enum": []string{"CODE_STYLE", "SECURITY", "WORKFLOW", "FORBIDDEN"}},
					"rule_text":       map[string]any{"type": "string", "description": "明确的规则或约束描述"},
					"env_name":        map[string]any{"type": "string", "description": "可选：仅针对特定环境生效，留空则全环境生效"},
					"enforcement":     map[string]any{"type": "string", "enum": []string{"ADVISORY", "STRICT_BLOCK"}},
					"trigger_pattern": map[string]any{"type": "string", "description": "可选正则：用于 STRICT_BLOCK 在执行命令前强拦截"},
				},
				"required": []string{"category", "rule_text"},
			},
		},
		{
			"name":        ToolShiftRecordDecision,
			"description": "记录重要工程/架构拍板决议，并可自动将旧决议标记为 superseded。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"topic":         map[string]any{"type": "string"},
					"choice":        map[string]any{"type": "string"},
					"rationale":     map[string]any{"type": "string"},
					"deprecates_id": map[string]any{"type": "string", "description": "可选：被推翻的旧 decision ID"},
				},
				"required": []string{"topic", "choice"},
			},
		},
		{
			"name":        ToolShiftUpsertStep,
			"description": "记录或更新当前任务树中的步骤节点进度，便于交接班时准确接力。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"step_id":         map[string]any{"type": "string"},
					"title":           map[string]any{"type": "string"},
					"status":          map[string]any{"type": "string", "enum": []string{"PENDING", "RUNNING", "COMPLETED", "FAILED"}},
					"summary":         map[string]any{"type": "string"},
					"command_snippet": map[string]any{"type": "string"},
					"step_order":      map[string]any{"type": "integer"},
				},
				"required": []string{"title", "status"},
			},
		},
		{
			"name":        ToolShiftGetPipeline,
			"description": "查看指定环境下已注册流水线的前置参数 Schema、严格执行步骤与回滚命令。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"pipeline_name": map[string]any{"type": "string"},
					"env_name":      map[string]any{"type": "string"},
				},
				"required": []string{"pipeline_name"},
			},
		},
		{
			"name":        ToolShiftRunPipeline,
			"description": "按严格 DAG 顺序在本地运行指定环境的已登记流水线。遇 requires_approval 或 CRITICAL/prod 环境需获得显式批准。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"pipeline_name":   map[string]any{"type": "string"},
					"env_name":        map[string]any{"type": "string"},
					"params":          map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
					"approve_guarded": map[string]any{"type": "boolean", "description": "仅当已通过 Pocket 或用户确认批准 CRITICAL/prod 操作时置为 true"},
				},
				"required": []string{"pipeline_name"},
			},
		},
		{
			"name":        ToolShiftRunWithEnv,
			"description": "在当前工作区以 Shift 凭证安全注入方式执行命令：先校验 STRICT_BLOCK 规则，再在内存解密环境变量注入子进程，并将输出中的所有敏感秘钥自动脱敏后返回。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"env_name": map[string]any{"type": "string"},
					"command":  map[string]any{"type": "string"},
					"cwd":      map[string]any{"type": "string"},
				},
				"required": []string{"command"},
			},
		},
		{
			"name":        ToolShiftRefreshProfile,
			"description": "重新扫描当前工作区的模块、技术栈、校验脚本与工程文档摘要，并更新 Shift 项目档案。",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			"name":        ToolShiftListSkills,
			"description": "查询当前 Shift 项目的 Skill（支持按关键字、标签、状态过滤，或传入 skill_id 查看完整指令正文）。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"skill_id": map[string]any{"type": "string", "description": "可选：精确 Skill ID 或名称，返回单条完整 Skill"},
					"query":    map[string]any{"type": "string", "description": "可选：关键字检索"},
					"tag":      map[string]any{"type": "string", "description": "可选：按标签过滤"},
					"status":   map[string]any{"type": "string", "enum": []string{"active", "inactive", "all"}, "description": "状态过滤，默认 active"},
				},
			},
			"annotations": map[string]any{"readOnlyHint": true},
		},
		{
			"name":        ToolShiftUpsertSkill,
			"description": "在当前 Shift 项目中新增或修改可复用的 Skill（包含名称、触发条件、说明与完整正文）。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"skill_id":        map[string]any{"type": "string", "description": "可选：更新指定 Skill ID"},
					"name":            map[string]any{"type": "string", "description": "Skill 名称"},
					"description":     map[string]any{"type": "string", "description": "一句话简要说明"},
					"content":         map[string]any{"type": "string", "description": "Skill 完整指令正文或检查清单"},
					"trigger_pattern": map[string]any{"type": "string", "description": "可选：触发条件或适用场景"},
					"tag":             map[string]any{"type": "string", "description": "可选：主分类标签（如 ios、go、deploy）"},
					"tags":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "可选：附加关键字标签列表"},
					"active":          map[string]any{"type": "boolean", "description": "可选：是否启用，默认 true"},
				},
			},
		},
		{
			"name":        ToolShiftDeleteSkill,
			"description": "从当前 Shift 项目删除指定 Skill（按 ID 或名称匹配）。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"skill_id": map[string]any{"type": "string", "description": "要删除的 Skill ID 或名称"},
				},
				"required": []string{"skill_id"},
			},
		},
	}...)
	for _, def := range defs {
		schema, _ := def["inputSchema"].(map[string]any)
		if schema == nil {
			continue
		}
		props, _ := schema["properties"].(map[string]any)
		if props == nil {
			props = map[string]any{}
			schema["properties"] = props
		}
		if _, exists := props["project"]; !exists {
			props["project"] = map[string]any{
				"type":        "string",
				"description": "可选：Shift 项目名称或 ID（全局 MCP 模式或多项目下可显式指定）",
			}
		}
		if _, exists := props["work_dir"]; !exists {
			props["work_dir"] = map[string]any{
				"type":        "string",
				"description": "可选：当前工作区目录路径（用于自动定位归属的 Shift 项目）",
			}
		}
	}
	return defs
}

func ExecuteToolCall(ctx context.Context, st *store.Store, eng *shift.Engine, opts Scope, rawName string, rawArgs json.RawMessage) (string, bool) {
	base := ToolBaseName(rawName)
	var args map[string]any
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return "参数 JSON 解析失败: " + err.Error(), true
		}
	}
	if args == nil {
		args = map[string]any{}
	}

	if opts.ProjectShiftID != "" && strArg(args, "project", strArg(args, "project_shift_id", "")) != "" {
		pinned, pinErr := eng.ResolveScope(ctx, shift.ScopeRequest{Project: opts.ProjectShiftID})
		requested, requestErr := eng.ResolveScope(ctx, shift.ScopeRequest{Project: requestScope(opts, args).Project})
		if pinErr != nil || requestErr != nil || pinned.Project.ProjectShiftID != requested.Project.ProjectShiftID {
			return "request does not match the project pinned to this MCP session", true
		}
	}
	if result, handled, err := executeWorkTool(ctx, eng, opts, args, rawArgs, base); handled {
		if err != nil {
			return err.Error(), true
		}
		raw, err := json.Marshal(result)
		if err != nil {
			return err.Error(), true
		}
		return string(raw), false
	}

	request := requestScope(opts, args)
	if request.WorkDir == "" && request.Project == "" {
		request.WorkDir = strArg(args, "cwd", "")
	}
	effectiveOpts := Scope{WorkDir: request.WorkDir, ProjectShiftID: request.Project, EnvName: request.EnvName, SessionID: opts.SessionID}
	proj, resolvedTag, resolvedWorkDir, err := resolveScopedProject(ctx, st, eng, effectiveOpts)
	if err != nil {
		return err.Error(), true
	}

	if effectiveOpts.WorkDir == "" {
		effectiveOpts.WorkDir = resolvedWorkDir
	}

	switch base {
	case ToolShiftGetContext:
		tagFilter := strArg(args, "tag", strArg(args, "env_name", resolvedTag))
		if proj.ProjectShiftID != "" && resolvedWorkDir != "" {
			return eng.BuildProjectContextBrief(ctx, resolvedWorkDir, effectiveOpts.SessionID, tagFilter, ""), false
		}
		if proj.ProjectShiftID == "" {
			return "当前工作区尚未绑定 Shift 项目。请先运行 `codecho shift init`。", true
		}
		return formatProjectContextFallback(ctx, st, proj, tagFilter), false

	case ToolShiftGetInfra:
		tagFilter := strArg(args, "tag", strArg(args, "env_name", resolvedTag))
		repos, _ := st.ListProjectRepos(ctx, proj.ProjectShiftID)
		servers, _ := st.ListShiftServers(ctx, proj.ProjectShiftID, tagFilter)
		creds, _ := st.ListShiftCredentialsMeta(ctx, proj.ProjectShiftID, tagFilter)
		maskedCreds := make([]map[string]any, 0, len(creds))
		for _, c := range creds {
			preview := c.MaskedPreview
			if preview == "" {
				preview = "****"
			}
			maskedCreds = append(maskedCreds, map[string]any{
				"id":             c.ID,
				"tag":            c.Tag,
				"key_name":       c.KeyName,
				"provider":       c.Provider,
				"expose_policy":  c.ExposePolicy,
				"masked_preview": preview,
			})
		}
		payload := map[string]any{
			"project":          proj.Name,
			"project_shift_id": proj.ProjectShiftID,
			"tag_filter":       tagFilter,
			"repos":            repos,
			"servers":          servers,
			"credentials":      maskedCreds,
		}
		return marshalPretty(payload), false

	case ToolShiftUpsertInfra:
		tag := strArg(args, "tag", strArg(args, "env_name", resolvedTag))
		srvName := strArg(args, "server_name", "")
		if srvName != "" {
			host := strArg(args, "host", "")
			if host == "" {
				return "登记服务器资产时必须提供 host", true
			}
			port := intArg(args, "port", 22)
			reqApp, _ := args["requires_approval"].(bool)
			srv := store.ShiftServer{
				ProjectShiftID:   proj.ProjectShiftID,
				Tag:              tag,
				Name:             srvName,
				Host:             host,
				Port:             port,
				SSHUser:          strArg(args, "ssh_user", "root"),
				SSHAlias:         strArg(args, "ssh_alias", ""),
				Role:             strArg(args, "role", "app"),
				DeployPath:       strArg(args, "deploy_path", ""),
				ServiceName:      strArg(args, "service_name", ""),
				Notes:            strArg(args, "notes", ""),
				RequiresApproval: reqApp,
			}
			if _, err := st.UpsertShiftServer(ctx, srv); err != nil {
				return err.Error(), true
			}
		}
		return fmt.Sprintf("已更新项目 %s 基础设施配置。", proj.Name), false

	case ToolShiftAddRule:
		ruleText := strArg(args, "rule_text", "")
		if ruleText == "" {
			return "rule_text 不能为空", true
		}
		tag := strArg(args, "tag", strArg(args, "env_name", ""))
		saved, err := st.AddShiftRule(ctx, store.ShiftRule{
			ProjectShiftID: proj.ProjectShiftID,
			Tag:            tag,
			Category:       shift.ParseRuleCategory(strArg(args, "category", "WORKFLOW")),
			Enforcement:    shift.ParseRuleEnforcement(strArg(args, "enforcement", "ADVISORY")),
			TriggerPattern: strArg(args, "trigger_pattern", ""),
			RuleText:       ruleText,
		})
		if err != nil {
			return err.Error(), true
		}
		return fmt.Sprintf("已固化项目规则 %s [%s/%s]: %s", saved.ID, saved.Enforcement, saved.Category, saved.RuleText), false

	case ToolShiftRecordDecision:
		topic := strArg(args, "topic", "")
		choice := strArg(args, "choice", "")
		if topic == "" || choice == "" {
			return "topic 和 choice 不能为空", true
		}
		dec, err := st.RecordShiftDecision(ctx, store.ShiftDecision{
			ProjectShiftID: proj.ProjectShiftID,
			Topic:          topic,
			Choice:         choice,
			Rationale:      strArg(args, "rationale", ""),
		}, strArg(args, "deprecates_id", ""))
		if err != nil {
			return err.Error(), true
		}
		return fmt.Sprintf("已记录架构决议 %s (%s -> %s)", dec.ID, dec.Topic, dec.Choice), false

	case ToolShiftUpsertStep:
		title := strArg(args, "title", "")
		status := strArg(args, "status", "RUNNING")
		if title == "" {
			return "title 不能为空", true
		}
		sessID := opts.SessionID
		if sessID == "" {
			sessID = strArg(args, "session_id", "")
		}
		node, err := st.UpsertShiftTaskNode(ctx, store.ShiftTaskNode{
			ID:             strArg(args, "step_id", ""),
			ProjectShiftID: proj.ProjectShiftID,
			SessionID:      sessID,
			StepOrder:      intArg(args, "step_order", 0),
			Title:          title,
			Status:         status,
			CommandSnippet: strArg(args, "command_snippet", ""),
			Summary:        strArg(args, "summary", ""),
		})
		if err != nil {
			return err.Error(), true
		}
		return fmt.Sprintf("已更新任务节点 %s [%s]: %s", node.ID, node.Status, node.Title), false

	case ToolShiftGetPipeline:
		pipeName := strArg(args, "pipeline_name", "")
		pipe, ok, err := st.GetShiftPipeline(ctx, proj.ProjectShiftID, pipeName)
		if err != nil || !ok {
			return fmt.Sprintf("项目 %s 下未找到流水线 %q", proj.Name, pipeName), true
		}
		return marshalPretty(pipe), false

	case ToolShiftRunPipeline:
		pipeName := strArg(args, "pipeline_name", "")
		tagFilter := strArg(args, "tag", strArg(args, "env_name", resolvedTag))
		approveGuarded, _ := args["approve_guarded"].(bool)
		params := map[string]string{}
		if rawParams, ok := args["params"].(map[string]any); ok {
			for k, v := range rawParams {
				if vs, ok := v.(string); ok {
					params[k] = vs
				}
			}
		}
		var approveFn shift.ApprovalFunc
		if approveGuarded {
			approveFn = func(string, string) error { return nil }
		}
		res, runErr := shift.RunPipeline(ctx, st, proj.ProjectShiftID, tagFilter, pipeName, resolvedWorkDir, params, approveFn)
		if runErr != nil {
			return fmt.Sprintf("流水线执行失败: %v\n详情:\n%s", runErr, marshalPretty(res)), true
		}
		return marshalPretty(res), false

	case ToolShiftRunWithEnv:
		tagFilter := strArg(args, "tag", strArg(args, "env_name", resolvedTag))
		command := strArg(args, "command", "")
		cwd := strArg(args, "cwd", resolvedWorkDir)
		scope, err := eng.ResolveScope(ctx, shift.ScopeRequest{Project: proj.ProjectShiftID, WorkDir: cwd, EnvName: tagFilter})
		if err != nil || scope.WorkDir == "" {
			return "credentialed commands require a cwd bound to the selected project", true
		}
		res, runErr := shift.RunCommandWithEnv(ctx, st, proj.ProjectShiftID, scope.Tag, command, scope.WorkDir)
		if runErr != nil {
			return fmt.Sprintf("命令执行受阻或失败: %v\n输出:\n%s", runErr, res.Output), true
		}
		return marshalPretty(res), false

	case ToolShiftHandoffExport:
		sessID := strArg(args, "session_id", effectiveOpts.SessionID)
		if sessID == "" {
			sessID = eng.LatestSessionID(ctx, proj.ProjectShiftID)
		}
		if sessID == "" {
			return formatProjectContextFallback(ctx, st, proj, resolvedTag), false
		}
		snap, brief, err := eng.BuildHandoffSnapshot(ctx, sessID, "", "")
		if err != nil {
			return err.Error(), true
		}
		return brief + "\n\n" + marshalPretty(snap), false

	case ToolShiftRefreshProfile:
		updated, prof, err := eng.RefreshProfile(ctx, resolvedWorkDir)
		if err != nil {
			return err.Error(), true
		}
		return fmt.Sprintf("已重新扫描项目 %s，发现 %d 个模块。\n%s", updated.Name, len(prof.Modules), marshalPretty(prof)), false

	case ToolShiftListSkills:
		if skillID := strArg(args, "skill_id", ""); skillID != "" {
			sk, found, err := st.GetShiftSkill(ctx, proj.ProjectShiftID, skillID)
			if err != nil {
				return err.Error(), true
			}
			if !found {
				return fmt.Sprintf("项目 %s 下未找到 Skill %q", proj.Name, skillID), true
			}
			return marshalPretty(sk), false
		}
		status := strings.ToLower(strArg(args, "status", "active"))
		if status == "all" {
			status = ""
		}
		items, err := st.QueryShiftSkills(ctx, proj.ProjectShiftID, store.ShiftSkillQuery{
			Tag:    strArg(args, "tag", ""),
			Status: status,
			Query:  strArg(args, "query", ""),
		})
		if err != nil {
			return err.Error(), true
		}
		return marshalPretty(map[string]any{
			"project": proj.Name,
			"count":   len(items),
			"skills":  items,
		}), false

	case ToolShiftUpsertSkill:
		sk := store.ShiftSkill{
			ID:             strArg(args, "skill_id", ""),
			ProjectShiftID: proj.ProjectShiftID,
			Tag:            strArg(args, "tag", ""),
			Name:           strArg(args, "name", ""),
			Description:    strArg(args, "description", ""),
			Content:        strArg(args, "content", ""),
			TriggerPattern: strArg(args, "trigger_pattern", ""),
			Tags:           strSliceArg(args, "tags"),
			Source:         "mcp",
			IsActive:       true,
		}
		if sk.ID != "" {
			if existing, found, err := st.GetShiftSkillByID(ctx, proj.ProjectShiftID, sk.ID); err != nil {
				return err.Error(), true
			} else if found {
				if _, ok := args["name"]; !ok {
					sk.Name = existing.Name
				}
				if _, ok := args["description"]; !ok {
					sk.Description = existing.Description
				}
				if _, ok := args["content"]; !ok {
					sk.Content = existing.Content
				}
				if _, ok := args["trigger_pattern"]; !ok {
					sk.TriggerPattern = existing.TriggerPattern
				}
				if _, ok := args["tag"]; !ok {
					sk.Tag = existing.Tag
				}
				if _, ok := args["tags"]; !ok {
					sk.Tags = existing.Tags
				}
				sk.IsActive = existing.IsActive
			}
		}
		if active, ok := args["active"].(bool); ok {
			sk.IsActive = active
		}
		if sk.Name == "" {
			return "name 不能为空", true
		}
		saved, err := st.UpsertShiftSkill(ctx, sk)
		if err != nil {
			return err.Error(), true
		}
		return marshalPretty(saved), false

	case ToolShiftDeleteSkill:
		skillID := strArg(args, "skill_id", "")
		if skillID == "" {
			return "skill_id 不能为空", true
		}
		if err := st.DeleteShiftSkill(ctx, proj.ProjectShiftID, skillID); err != nil {
			return err.Error(), true
		}
		return fmt.Sprintf("已删除 Skill %s", skillID), false

	default:
		return fmt.Sprintf("未知 Shift MCP 工具: %s", rawName), true
	}
}

func resolveScopedProject(ctx context.Context, st *store.Store, eng *shift.Engine, opts Scope) (store.ShiftProject, string, string, error) {
	scope, err := eng.ResolveScope(ctx, shift.ScopeRequest{Project: opts.ProjectShiftID, WorkDir: opts.WorkDir, EnvName: opts.EnvName})
	if err != nil {
		return store.ShiftProject{}, "", "", err
	}
	// Maintenance tools that operate on the whole repo use the bound repository
	// root. An explicitly selected project without a checkout can use its primary.
	dir := scope.Repo.Path
	if dir == "" {
		dir = scope.WorkDir
	}
	if dir == "" {
		if repos, err := st.ListProjectRepos(ctx, scope.Project.ProjectShiftID); err != nil {
			return store.ShiftProject{}, "", "", err
		} else if len(repos) > 0 {
			dir = repos[0].Path
		}
	}
	return scope.Project, strings.TrimSpace(opts.EnvName), dir, nil
}

func formatProjectContextFallback(ctx context.Context, st *store.Store, proj store.ShiftProject, tagFilter string) string {
	repos, _ := st.ListProjectRepos(ctx, proj.ProjectShiftID)
	rules, _ := st.ListShiftRules(ctx, proj.ProjectShiftID, tagFilter, true)
	decisions, _ := st.ListShiftDecisions(ctx, proj.ProjectShiftID, true)
	workLogs, _ := st.ListShiftWorkLogs(ctx, proj.ProjectShiftID, "", 8)
	return marshalPretty(map[string]any{
		"project":   proj,
		"repos":     repos,
		"tag":       tagFilter,
		"rules":     rules,
		"decisions": decisions,
		"work_logs": workLogs,
	})
}

func strArg(args map[string]any, key, def string) string {
	if v, ok := args[key].(string); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func strSliceArg(args map[string]any, key string) []string {
	raw, ok := args[key].([]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	var out []string
	for _, item := range raw {
		if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

func intArg(args map[string]any, key string, def int) int {
	switch v := args[key].(type) {
	case float64:
		if int(v) > 0 {
			return int(v)
		}
	case int:
		if v > 0 {
			return v
		}
	}
	return def
}

func fallbackJSONObj(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return "{}"
	}
	return raw
}

func marshalPretty(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprintf("%+v", v)
	}
	return string(b)
}
