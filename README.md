# Codecho Shift

Codecho Shift is the Go module for project binding and discovery, repository
scanning, rules and architecture decisions, credential storage and command
redaction, pipelines, and cross-agent handoff context. It exposes project
commands in `shiftcli` and MCP tools and host registration in `mcp`.

Codecho Worker embeds this module and provides the existing encrypted SQLite
connection, session history, CLI entry point, and MCP transport. Existing
`codecho shift` commands, project anchors, and MCP server registrations use
the same database and configuration. The module does not depend on Worker
or the CPS wire protocol.

## Continue work across agents

Shift represents durable work as **Project → WorkItem → Handoff**. Independent
agents share the same encrypted, local store through either CLI or MCP.
Worker-hosted agents start with a compact view of the same project, task
candidates and applicable hard rules.

```sh
codecho shift work create 'Make the retry contract explicit' --workdir /path/to/repo
codecho shift handoff publish --workdir /path/to/repo --file handoff.json
codecho shift brief --workdir /path/to/receiver --work-item work_...
codecho shift search --workdir /path/to/receiver --work-item work_... '重试' 'shift-mcp.sock'
```

MCP exposes `shift_create_work_item`, `shift_publish_handoff`,
`shift_bootstrap`, `shift_search_context`, and `shift_close_work_item`.
Publish successors with the current handoff ID as `previous_id`. If multiple
open items match a checkout, the reader returns candidates and leaves
selection to the caller. An explicit handoff compares its Git baseline and
uncommitted files against the receiving worktree. Files and patches stay
in Git or the source worktree.

Search reads current project records and a bounded set of tracked Markdown
files. The in-process inverted index uses Han bigrams, keyword and identifier
matching, with small excerpts and typed source references. Search output also
labels formal policy, approved decisions, observed facts, and working notes
separately. Its evidence byte budget does not trim applicable hard rules.
Cross-project search and cross-machine synchronization are outside this
local workflow.

The development checkout is a sibling of `codecho-worker`. Run
`./scripts/check` here to check the module or run the Worker's check script
to verify the integrated CLI, MCP, and session flows.

The [Codecho Shift skill](skills/codecho-shift/SKILL.md) documents the agent
workflow for a bound project. To install it in Codex, link or copy the
`skills/codecho-shift` directory into `~/.agents/skills`, including its
`references` directory.

For Worker, Pocket, and Desktop integration, see the
[project browsing guide](docs/shift-project-browse.md).
