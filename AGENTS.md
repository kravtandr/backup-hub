<!-- provenance
source: https://github.com/kravtandr/vibe-coding-guidelines
revision: 6023d2ee89e2eef93cd54858a1aa179ace7490ea
reference-release: v0.2.0
templates: AGENTS.md, DEPLOYMENT.md, adr/0000-template.md
setup-date: 2026-12-26
This records origin, not permission to overwrite project-owned rules.
-->

# Agent rules for Backup Hub

## Scope and project map

These rules apply repository-wide. Backup Hub is one Go application with a React console.
Start at `cmd/backup-hub`. Use `internal/hub` for the project API and queue,
`internal/client` for CLI and MCP, `internal/worker` for local scheduling,
`internal/engine` for restic and PostgreSQL, and `web/src` for the console.
Exercise cross-process behavior in `internal/integration` and `scripts/smoke.test.mjs`,
and console logic in `web/test`. Keep secrets out of source control. Use isolated
disposable environments and synthetic data for tests. Never switch production
traffic or remove backup history through an agent operation.

Keep permanent rules and commands here. Load only the context needed.

- Read `README.md` or `README.ru.md` for setup and development,
  `docs/architecture/backup-hub-v0.2.md` and `docs/adr/` for design decisions,
  `docs/operations.md` for infrastructure, `docs/containers.md` for Docker Compose
  and k3s, and `docs/recovery.md` for restore drills.
  Read `DEPLOYMENT.md` before deploying.
- Use the `backup-hub` skill in `skills/backup-hub/SKILL.md` for backup operations.
  Read `skills/backup-hub/references/secure-vps.md` only for VPS setup or review.
  Load a skill only for a matching task.

## Commands and gates

| Gate | Configuration | Command or control | Scope | Rationale |
| --- | --- | --- | --- | --- |
| Setup | REQUIRED | `make setup` | clean checkout | Install verified local tools and locked dependencies |
| Verification procedure | REQUIRED | `make verify` | whole project | Run lint, full tests, build, packaged standby restore and Docker Compose recovery in order |
| Lint/static analysis | REQUIRED | `make lint` | Go and console | Check formatting, go vet and TypeScript |
| Fast tests | REQUIRED | `make test-fast` | whole project | Short Go suite and Node tests without external services |
| Full tests | REQUIRED | `make test` | whole project | Race checks, real restic, TLS storage isolation and PostgreSQL in Docker |
| Build/typecheck/package | REQUIRED | `make build` | console and executable | Typecheck, build Vite and embed the console in the Go binary |
| Pre-commit | REQUIRED | `git hook run pre-commit` | whole checkout | Lint and fast tests are local and cover every affected component |
| CI | REQUIRED | `.github/workflows/verify.yml` job `verify` | PRs, main and release branches | Exercise setup and full verification in a clean checkout |
| Merge protection | REQUIRED | GitHub required check `verify` | main | Enforce the CI result before merge through branch rules |

Install the native hook with `make hooks` after `make setup`. The installer
preserves an existing hooks manager. See `README.md` for prerequisites.
Use `make test-compose` for the isolated Compose drill. For k3s changes,
`make test-k3s` uses k3d and kubectl with a temporary kubeconfig and cluster.
The external main branch rule is an owner's repository setting.

Run `REQUIRED` commands exactly as written. `N/A` means inapplicable;
`BLOCKED` means applicable but not configured. Explain both. Never invent
a command, substitute a no-op, or store per-run results in this table.
Report blocked or unavailable checks as `NOT_RUN` with a reason; `N/A`
has no run result.

## Behavior rules

**Preservation.** Never overwrite or revert unrelated changes. Reuse existing
mechanisms; get explicit approval before deleting, disabling or replacing
configuration.

**Project README.** Always maintain two full root versions: `README.md`
(English, primary) and `README.ru.md` (Russian). Link to both languages
immediately below each title, including the current language. Update both
in the same change; keep instructions, examples and commands equivalent.

**Agent skill.** Any change that affects how an agent interacts with Backup Hub
MUST update `skills/backup-hub/SKILL.md` and any affected skill references in
the same change. This includes changes to CLI commands, MCP tools, API contracts,
configuration, permissions and workflows. Keep instructions and examples in sync
with the implementation.

**Parallel edits.** Use separate Git worktrees when concurrent edits could
interfere through shared files, generated outputs, the index or branch
switches. If isolation is needed but unavailable, serialize the changes.
Read-only work and non-conflicting edits need no extra worktree.

**Tests.** New or changed executable behavior MUST have automated tests
unless the test gate is explicitly `N/A`. Bug fixes SHOULD include a
regression test that fails without the fix.

**Verification.** After the last material change, run the verification
procedure and every affected `REQUIRED` gate when prerequisites allow.
For each check performed, report the command or control, `PASS` or `FAIL`,
and evidence (exit code and concise output for commands). Note pre-existing
failures in the evidence. Never claim success with an applicable blocker,
failure or missing result. Never weaken checks, add unexplained exclusions
or bypass hooks with `--no-verify` or equivalent.

Local hooks provide feedback, CI verifies a revision, and branch protection
or merge rules enforce checks. CI runs the same canonical full commands.
Only report CI success for an observed run of the exact revision.

**Facts.** Ask rather than invent commands, environments, URLs, credentials
or repository settings. Never expose secrets in files, logs, ADRs or reports.

## Architecture decision records

Use the next free identifier in `docs/adr/`. Record decisions before or
with a dependency setting project-wide or architectural policy; a new
framework, database, protocol, CI provider or hook manager; architecture
or module-boundary changes; breaking public interface changes; and other
decisions costly or risky to reverse. Routine updates and easily reversible
local choices need no ADR.

## Deployment

Overall runbook state: READY (production only; no dev target). Guideline setup and updates
never deploy. Each deployment requires a `READY` target in `DEPLOYMENT.md`,
current access and passing pre-deployment gates for the exact revision or
artifact. Follow the runbook, including post-deployment checks and rollback
policy.

**Dev.** After a substantial change, you MUST deploy the verified revision
to the project's designated dev environment without asking for approval.
Judge the combined runtime impact, not diff size: changes to user-visible
UI, behavior, APIs, data handling or effective runtime configuration count.
Docs, tests, formatting and refactors alone with no runtime impact do not
trigger deployment. If dev does not exist, skip it. If the target is unclear
or a prerequisite is missing, do not deploy; report the blocker. Never
substitute another environment. Report each deployment's revision and
check results, including failures.

**Production.** Require an explicit user request for this deployment and
separate explicit approval after presenting the target, revision, command,
evidence and rollback plan. A dev deployment never authorizes production.
