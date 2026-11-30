package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zl875136491/codecho-shift"
)

const (
	ToolShiftBootstrap     = "shift_bootstrap"
	ToolShiftSearchContext = "shift_search_context"
	ToolShiftCreateWork    = "shift_create_work_item"
	ToolShiftPublish       = "shift_publish_handoff"
	ToolShiftCloseWork     = "shift_close_work_item"
)

func workToolDefinitions() []map[string]any {
	text := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	list := func(description string) map[string]any {
		return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": description}
	}
	readProps := func() map[string]any {
		return map[string]any{
			"work_item_id": text("The stable Shift task ID, independent of agent sessions."),
			"handoff_id":   text("The exact published handoff to read."),
			"env_name":     text("Environment for project rules and evidence."),
		}
	}
	tool := func(name, description string, readOnly bool, props map[string]any, required ...string) map[string]any {
		schema := map[string]any{"type": "object", "properties": props}
		if len(required) > 0 {
			schema["required"] = required
		}
		return map[string]any{"name": name, "description": description, "inputSchema": schema,
			"annotations": map[string]any{"readOnlyHint": readOnly}}
	}
	search := readProps()
	search["intent"] = text("Task goal or question.")
	search["queries"] = list("Batch of up to eight keywords, questions, paths, or symbols.")
	search["kinds"] = list("Optional filters: repository, module, document, rule, decision, pipeline, server, skill, work_item, handoff, capability.")
	search["max_results"] = map[string]any{"type": "integer", "minimum": 1, "maximum": 20}
	search["budget_bytes"] = map[string]any{"type": "integer", "description": "Compact JSON byte budget for evidence (excludes bootstrap and hard rules)."}
	return []map[string]any{
		tool(ToolShiftBootstrap, "Read binding, all applicable hard rules and the selected handoff or candidate tasks. Use an explicit ID to resume a specific task. Call search instead if you also need project evidence.", true, readProps()),
		tool(ToolShiftSearchContext, "In one read, get project bootstrap plus ranked evidence and capabilities for a batch of queries. Use the actual working directory; ambiguous handoffs return candidate IDs.", true, search),
		tool(ToolShiftCreateWork, "Create a Shift work item with a stable ID that other agents can resume.", false,
			map[string]any{"title": text("Short task title."), "objective": text("What this work item is meant to achieve.")}, "title"),
		tool(ToolShiftPublish, "Append a structured handoff to an open Shift work item. The server captures Git state from your bound work_dir. Pass the last handoff ID as previous_id when updating. Never include secrets.", false,
			map[string]any{
				"work_item_id": text("Open work item ID."), "previous_id": text("Last handoff ID, omitted only on first publication."),
				"author": text("Agent/driver label supplied by the caller."), "summary": text("Short, factual snapshot of the work."),
				"completed": list("Completed items."), "notes": list("Working decisions and hypotheses, not formal rules or ADRs."),
				"next_steps": list("What to do next."), "blockers": list("What is blocked and why."),
				"evidence": list("File, revision or Shift record references."),
				"verification": map[string]any{"type": "array", "items": map[string]any{"type": "object",
					"required": []string{"command", "status"}, "properties": map[string]any{
						"command": text("Command actually attempted or planned."), "summary": text("Concise result."),
						"status": map[string]any{"type": "string", "enum": []string{"passed", "failed", "not_run"}},
					}}},
			}, "work_item_id", "summary", "work_dir"),
		tool(ToolShiftCloseWork, "Close a finished work item. Its published handoffs remain available by ID and through search.", false,
			map[string]any{"work_item_id": text("Work item ID to close.")}, "work_item_id"),
	}
}

func requestScope(opts Scope, args map[string]any) shift.ScopeRequest {
	return shift.ScopeRequest{
		Project: strArg(args, "project", strArg(args, "project_shift_id", opts.ProjectShiftID)),
		WorkDir: strArg(args, "work_dir", opts.WorkDir),
		EnvName: strArg(args, "tag", strArg(args, "env_name", opts.EnvName)),
	}
}

func executeWorkTool(ctx context.Context, eng *shift.Engine, opts Scope, args map[string]any, raw json.RawMessage, tool string) (any, bool, error) {
	scope := requestScope(opts, args)
	read := shift.ReadRequest{ScopeRequest: scope, WorkItemID: strArg(args, "work_item_id", ""), HandoffID: strArg(args, "handoff_id", "")}
	decode := func(dst any) error {
		if len(raw) == 0 {
			return nil
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			return fmt.Errorf("invalid arguments for %s: %w", tool, err)
		}
		return nil
	}
	switch tool {
	case ToolShiftBootstrap:
		res, err := eng.Bootstrap(ctx, read)
		return res, true, err
	case ToolShiftSearchContext:
		var req shift.SearchRequest
		if err := decode(&req); err != nil {
			return nil, true, err
		}
		req.ReadRequest = read
		res, err := eng.Search(ctx, req)
		return res, true, err
	case ToolShiftCreateWork:
		res, err := eng.CreateWork(ctx, scope, strArg(args, "title", ""), strArg(args, "objective", ""))
		return res, true, err
	case ToolShiftPublish:
		var req shift.PublishRequest
		if err := decode(&req); err != nil {
			return nil, true, err
		}
		req.ScopeRequest, req.SessionID = scope, opts.SessionID
		res, err := eng.Publish(ctx, req)
		return res, true, err
	case ToolShiftCloseWork:
		if strings.TrimSpace(read.WorkItemID) == "" {
			return nil, true, fmt.Errorf("work_item_id is required")
		}
		res, err := eng.CloseWork(ctx, scope, read.WorkItemID)
		return res, true, err
	default:
		return nil, false, nil
	}
}
