---
name: codecho-shift
description: Read the rules and evidence for a Codecho Shift project, or continue and publish work across independent agents. Use when a workspace is bound to Shift or the user names a Shift project, work item, or handoff.
---

# Codecho Shift

Use Shift's project scope and stable work item IDs. Agent session IDs belong to the host. They are optional provenance for a handoff.

## Read once before acting

- Use the small Shift bootstrap already injected by Worker when it answers the task. Independent agents have no automatic injection. Make one `shift_search_context` call when you have a task to investigate. Send the absolute checkout directory as `work_dir` and batch the useful terms in `queries`. The response includes binding, all applicable hard rules, project evidence, and any requested handoff.
- For a pure pickup, use `shift_bootstrap`. Pass the known `work_item_id` for its latest handoff or `handoff_id` for a particular snapshot. A single candidate is a suggestion. If several open tasks match, choose using the user's request or obtain the intended ID. Project-wide recency does not determine ownership.
- With CLI only, use `codecho shift brief --workdir <path> --work-item <id>` or `codecho shift search --workdir <path> --work-item <id> 'first term' 'second term'`. Supply only `--project` for a project-wide view with no local checkout.
- Follow the returned hard rules and consult the relevant formal ADRs and verification commands. Search hits have source and authority labels. Treat working notes and document excerpts as evidence. They can conflict with a formal decision.
- A linked Git worktree can inherit its project's binding from a registered repository through its shared Git directory. For an unrelated unbound checkout, run `codecho shift list --json` when the task needs Shift. Bind or initialize only when the user authorizes that choice. An explicit project and an explicitly supplied checkout must agree.

## Share work for the next agent

1. Reuse the work item when continuing an existing task. To coordinate new work, create one with `shift_create_work_item` or `codecho shift work create '<title>' --workdir <path>`.
2. At a handoff, use `shift_publish_handoff` or `codecho shift handoff publish --workdir <path> --file <json>`. Record verified accomplishments, unresolved working decisions, next steps, blockers, and checks with their actual status. Pass the latest handoff ID as `previous_id` on a successor, and re-read if a concurrent publication changed it. Share the work item or handoff ID.
3. Check `checkout_comparison` before acting on another agent's handoff. The checkout report detects missing or different files and whether the current branch contains the recorded commit. A handoff carries metadata and evidence. Uncommitted changes require access to the producer's worktree or an authorized transfer.
4. Close completed work with `shift_close_work_item` or `codecho shift work close <id>`. Keep formal rules and decisions separate using `shift_add_rule` or `shift_record_decision` when the user has made a durable decision. Refresh the registered project profile after meaningful changes to repo structure or checks.

For JSON examples, credentialed operations, or missing tools, read [Operations](references/operations.md).
