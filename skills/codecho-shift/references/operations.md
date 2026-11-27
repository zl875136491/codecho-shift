# Shift operations

## Binding and config

- Discover a directory's binding with `codecho shift status --workdir <path>`. Inspect an explicitly selected project with `--project <name-or-id>` and list candidates with `codecho shift list --json`.
- Register a second clone or worktree with `codecho shift bind <name-or-id> --workdir <repo-root>`. To create a new project, use `codecho shift init --name <name> --workdir <repo-root>`.
- Binding and initialization write `.codaway/shift_info.yaml` and can sync MCP registrations for enabled host drivers. Initialization and profile scans can initialize Git if missing. Use the intended repo root for scans. They can register discovered subrepos and update local Git excludes.
- Use `codecho shift brief --workdir <path>` or `shift_bootstrap` to verify the result.

## Credentialed commands and pipelines

- Use `shift_get_infra` with the project and environment to look up server and credential metadata. It returns masked previews. Reference credentials by environment variable name in `shift_run_with_env`, with an explicit `env_name` or `tag` and verified absolute `cwd`. A tagged run includes untagged credentials and prefers tagged values for duplicate keys. An untagged run can load credentials across tags.
- Use the command's normal environment-based authentication. Avoid dumping the environment, enabling shell tracing, or copying values out of the subprocess. Output redaction is a backstop. If the secure tool is unavailable, report the limitation before attempting any credentialed operation. The `codecho shift` CLI exposes registered pipeline runs but has no general `run-with-env` subcommand.
- Inspect the registered pipeline with `shift_get_pipeline` before running it. Review the tag, target server, repository, step commands and working directories, parameters, approval gates, and rollback command. Select by pipeline ID if names repeat; the lookup is by ID or name. An explicit run tag can override the stored tag, and the provided working directory may take precedence over the pipeline's repository default.
- Use `shift_run_pipeline` with the verified scope. With CLI only, use `codecho shift pipeline list --workdir <path> --tag <tag>` to identify the pipeline. Obtain its definition before running it if the listing does not show the commands. The runner gates steps according to the pipeline, server, and step settings. Confirm authorization for the specific production or guarded operation before setting `approve_guarded: true` or adding CLI `--yes`. A missing approval flag is not a dry run because earlier unguarded steps can execute.
- After a failure, inspect which steps completed and any rollback output before retrying. A rollback attempt does not establish that the external state was restored.

## Handoff

Use a stable work item rather than an agent session ID. From its bound
checkout, the producer can publish the following body with
`shift_publish_handoff` or `codecho shift handoff publish --workdir <path> --file <json>`.

```json
{
  "work_item_id": "work_...",
  "author": "claude",
  "summary": "The agreement test covers the first two failure cases.",
  "completed": ["Added the scoped fixture"],
  "notes": ["The third case may need a separate code path."],
  "next_steps": ["Add and exercise the third failure case"],
  "evidence": ["tests/agreement_test.go"],
  "verification": [{"command": "go test ./tests", "status": "passed"}]
}
```

- For MCP, supply the absolute `work_dir` in the body. CLI uses its `--workdir` flag. The server records the Git checkout, branch, HEAD, and a bounded set of changed paths. Agent labels are self-reported.
- Include `previous_id` after the first publication. A mismatch means another agent advanced the handoff, so read it again before publishing a successor.
- Use the exact `handoff_id` to read a historical snapshot. If the checkout differs, obtain the correct worktree or commit before resuming. If the comparison is partial, review the evidence and Git state instead of assuming everything transferred.
- Use `codecho shift export` for Worker session history. Legacy clients that already call `shift_handoff_export` can still use it. Review those exports before sharing because they can contain conversation excerpts.
- `codecho shift to <driver> --workdir <path> --session <id>` prepares a Worker-specific session handoff. `--local` starts the target driver in this terminal.

## Diagnostics

- If MCP is missing, check whether `codecho shift status` can read the project and use `codecho doctor` and `codecho agent list` to inspect the installation and enabled drivers. A working CLI with missing session tools points to the host registration or session loading path.
- The host entry is named `codecho-shift` and starts `codecho shift mcp`. `codecho shift sync-gui` rewrites registrations across supported hosts according to enabled drivers. Use it for an authorized registration repair. Verify tool discovery in the host after it reloads the configuration.
- The stdio proxy can retry idempotent reads across a Worker restart. If a write or execution loses its response, inspect the resulting records or external state before issuing it again.
