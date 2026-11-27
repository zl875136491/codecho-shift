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

The development checkout is a sibling of `codecho-worker`. Run
`./scripts/check` here to check the module or run the Worker's check script
to verify the integrated CLI, MCP, and session flows.

The [Codecho Shift skill](skills/codecho-shift/SKILL.md) documents the agent
workflow for a bound project. To install it in Codex, link or copy the
`skills/codecho-shift` directory into `~/.agents/skills`, including its
`references` directory.
