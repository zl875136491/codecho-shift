---
name: codecho-shift
description: Work with a Codecho Shift project through the codecho-shift MCP tools or codecho shift CLI. Use when checking or changing a Shift binding, reading a bound project's rules and architecture decisions, updating shared project context, running a registered Shift operation, or handing a session to another agent.
---

# Codecho Shift

Use Shift for shared context in a bound project. The host runs the MCP server as `codecho shift mcp`. Use the available `shift_*` tools first and the installed `codecho shift` CLI for missing tools or CLI-only operations. Use the current tool schemas and `codecho shift <subcommand> --help` for argument details.

## Find the project before acting

1. Call `shift_get_context` with the absolute `work_dir` of the intended repository, or run `codecho shift status --workdir <path>` if MCP is unavailable. Confirm the returned project and repository match the task. A global MCP server can return the only known project even when the supplied directory is unbound. If the match is unclear, check the directory with `status --workdir` without `--project`.
2. Once bound, read the relevant active rules, architecture decisions, and module check commands. Use `shift_get_infra` only when the task needs server or credential metadata. In projects with several repos or clones, use the target repo and its checks. An explicit `project` selects a project and can resolve to a different checkout if the supplied directory does not belong to it.
3. If the directory is unbound and the task needs Shift, use `codecho shift list --json` to find candidates. Bind an existing project or initialize a new one only when the user has authorized that choice. Read [Operations](references/operations.md#binding-and-config) for the commands and their side effects. If the user elects to work outside Shift, continue without creating a binding. For a Worker session paused at `SHIFT_BINDING_REQUIRED`, resolve it through the offered binding flow.

## Work and leave useful context

- Follow active project rules and decisions within the user's request. Honor `STRICT_BLOCK` even outside the Shift runner. If a requested change would replace an active decision, resolve the conflict before recording the new one with `deprecates_id`.
- Record durable choices through `shift_record_decision` and standing user rules through `shift_add_rule`. Keep one-off instructions and unapproved proposals out of project records. Use the matching `codecho shift decision` or `codecho shift rule` command when MCP is unavailable.
- Use `shift_upsert_step` for milestones on tracked work. Update the same `step_id` as the state changes and use the relevant session ID when known. Include verified results and blockers. Use `shift_refresh_profile` or `codecho shift scan --workdir <repo-root>` when the repo layout, engineering guidance, or check commands change.
- Before a handoff, export the scoped project and session with `shift_handoff_export` or `codecho shift export --workdir <path> --session <id> --format prompt`. Include completed checks and the next action. For transferring execution, see [Operations](references/operations.md#handoff).

## Work with credentials or pipelines

Confirm the project, checkout, and intended environment tag. Use Shift's guarded execution tools for commands that require stored credentials. An empty tag on a credentialed command can select credentials across tags. Keep credential values out of command text, logs, exports, and shared records. Read [Operations](references/operations.md#credentialed-commands-and-pipelines) before executing a credentialed command or registered pipeline.

For a missing MCP tool or interrupted call, use [Operations](references/operations.md#diagnostics).
