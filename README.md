# Backup Hub

[English](README.md) · [Русский](README.ru.md)

<img align="right" src="web/public/squirrel.png" alt="" width="100" height="100" />

Backup Hub is a self-hosted backup service for agents and people. The owner authorizes sources, repositories and restore targets. The agent schedules and runs operations through MCP, the CLI or HTTP. Workers cache their policies. Primary backups continue while the Hub is offline; new replica transfers require the Hub.

```mermaid
flowchart LR
  Agent["Agent · MCP / CLI"] --> API["Hub · HTTPS API"]
  Browser["Web console"] --> API
  API --- HubDB[(Hub SQLite)]
  API --> TG["Telegram"]
  W["Worker · scheduler"] -->|"outbound mTLS"| API
  W --- WDB[(Local SQLite)]
  Src["Files / pg_dump"] --> W
  W <-->|"restic"| Repo["Local volume · S3 · REST · SFTP"]
  W --> R["Isolated target"]
  W -->|"trusted backup"| M["External monitor"]
```

## Quick start

Development requires macOS or Linux on arm64/amd64, Bash, Make, curl, tar, bzip2, Node.js 26 and npm. The full test suite also uses Docker, `htpasswd` and a C compiler for the Go race detector. You can run the demo without Docker.

```sh
make setup
make demo
```

Open [127.0.0.1:8787](http://127.0.0.1:8787). The demo creates temporary keys and real encrypted snapshots of synthetic files. Switch between `studio` (three jobs) and `shop` (one job). Both have a `documents` job with different data, workers and storage. Use the extra `archive` source in the first project to create your own job. Select “Восстановить” (Restore) to preview a restore plan. Choose `sandbox` for a disposable test or `recovery` to keep the result until you stop the demo.

The demo listens on loopback only and requires no browser token. Anyone on the machine who can reach that port can control the demo. Never expose this port through a proxy. Press `Ctrl+C` to remove the sandbox. To choose a different port after building, run `PATH="$PWD/.tools/bin:$PATH" .build/backup-hub demo --port 18787`.

## Docker Compose and k3s

For a persistent local example, run these commands once from the repository root with Bash, Docker BuildKit and Compose v2 or newer. The image builds the console and includes the CLI, worker, restic and PostgreSQL 17 client.

```sh
docker build -t backup-hub:local .
bash deploy/init.sh compose
docker compose --env-file .runtime/compose/compose.env up -d --wait
docker compose --env-file .runtime/compose/compose.env run --rm -T agent
```

Open [https://127.0.0.1:8443](https://127.0.0.1:8443) after trusting `.runtime/compose/install/agent/ca.pem` in a dedicated browser profile. Use `agent/token` from that installation in the sign-in form. The example grants access to a synthetic file. [Apply the project contract, verify a restore and replace the sample storage](docs/containers.md). Keep `authority` offline. For subsequent starts, use only the `up` command.

For **k3s**, build the same image, [import it on each eligible node](docs/containers.md#k3s) and set `CONTEXT` to the intended kubectl context. Use a fresh namespace on a cluster with `local-path`. Stop Compose first if using the same local port.

```sh
bash deploy/init.sh k3s
bash deploy/k3s/install.sh "$CONTEXT" backup-hub
kubectl --context "$CONTEXT" -n backup-hub port-forward --address 127.0.0.1 service/backup-hub 8443:8443
```

Use the same URL with the credentials from `.runtime/k3s/install`. The installer creates three PVCs and a ClusterIP service. The sample repository shares the node's failure domain. Use independent storage before relying on it for real data.

## Separate processes and persistent state

Run this development example from the repository root. After `make setup`, run the following commands once.

```sh
make build
node examples/local.mjs
```

The script creates a **new** directory at `.runtime/studio`, a `proof.txt` file, a dedicated local repository and private configuration files. It refuses to reuse the same path. This single-disk example is for learning.

Start the Hub and worker in separate terminals.

```sh
.build/backup-hub hub --config .runtime/studio/hub/hub.json
```

```sh
PATH="$PWD/.tools/bin:$PATH" .build/backup-hub worker --config .runtime/studio/worker/worker.json
```

Use the agent client in a third terminal. The CLI prints JSON. To use the console at `https://127.0.0.1:8443`, first trust the public `hub/ca.pem` in a dedicated browser profile. Only enter the token from the appropriate private file in the login form. Keep certificate verification enabled.

```sh
bhctl() { .build/backup-hub ctl --config .runtime/studio/agent/client.json "$@"; }
bhctl capabilities
bhctl policy-preview examples/documents.json
read -r PREVIEW_TOKEN  # Paste previewToken after reviewing the plan
bhctl policy-apply examples/documents.json "$PREVIEW_TOKEN"
bhctl status
```

For both creation and updates of a single job, review `next` (including the worker and full repository ID) and use `previewToken` from that response. The numeric `expectedRevision` is informational only. On `STALE_REVISION`, preview and review again. Once `ackRevision` matches `revision`, start the first backup.

```sh
bhctl backup documents first-documents
bhctl runs documents
bhctl snapshots documents
```

If the response is lost, retry with the same key. Use a new key for a new operation. After the first successful backup, the worker runs its first scheduled restore test automatically. Check `testedAt` on the exact snapshot in `snapshots`; the latest test of the job may refer to a different snapshot. [Restore data and verify the result](docs/recovery.md).

Coordinate upgrades: export state first, then upgrade Hub, workers and clients in that order. An old worker's numeric acknowledgment without a plan digest no longer counts. If `PLAN_DIVERGED` appears after a rollback, the owner must reconcile and approve a new revision. `status` lists only open incidents; page through history with `bhctl incidents` and `bhctl incidents "$LAST_INCIDENT_ID"` (up to 500 entries). [Reconciliation procedure](docs/recovery.md).

## Reliability and diagnostics

Use the persistent example above. `doctor` checks local settings without sending alerts or creating a database. Only `--probe` contacts the Hub and reads the configured repository IDs. It does not prove write access, immutability or recoverability. A failed check exits nonzero.

```sh
.build/backup-hub doctor --config .runtime/studio/hub/hub.json
PATH="$PWD/.tools/bin:$PATH" .build/backup-hub doctor --config .runtime/studio/worker/worker.json
PATH="$PWD/.tools/bin:$PATH" .build/backup-hub doctor --config .runtime/studio/worker/worker.json --probe
bhctl summary
bhctl reliability
```

The console opens on **Общий обзор** (All projects, `#summary`). See fresh backups, workers, incidents and storage across the projects your token can read. Select a project for its own overview (`#overview`). Local repository volumes show used (including reserved), free and total bytes, fill percentage and an estimate when available. Jobs sharing a destination do not multiply its space. For REST, SFTP and S3, configure a [storage pool measurement](docs/operations.md#storage-pools) on the Hub. Missing or stale measurements and unknown quotas are not zero free space.

The **Reliability** page, CLI and MCP expose `summary` for explicitly granted projects and `reliability` for one project. `GET /healthz` checks HTTP, `GET /readyz` also checks local SQLite. For `GET /metrics` use HTTPS, a viewer bearer token and `X-Backup-Project` for multi-project credentials. Point age is measured against the configured RPO; data restore duration excludes the application restart and cutover.

Manual `backup` and `verify` have a one-hour start deadline. Reuse the same key after a lost reply. Reconcile uncertain delivery before requesting another operation. Suspect snapshots (`reviewReason`) remain available for explicit review but do not advance the trusted recovery point or signal the external monitor. A complete catalogue after `verify` can flag missing snapshots, which cannot be selected for recovery.

Only local owner settings enable scheduled full reads, minimum history checks, additional PostgreSQL validation, standby drills, automatic state exports, Telegram reminders and escalation. Review [configuration, thresholds and limitations](docs/operations.md#надёжность-и-диагностика) before enabling them. Keep independent copies of exports and credentials. No automatic pruning or production switch is enabled.

## Retention and independent copies

Choose **Задачи → Отбор точек хранения** or set `retention` on each job. [One S3 destination](examples/s3-only.json) can select only the latest point (`{"last":1}`) or use GFS (`{"daily":7,"weekly":4,"monthly":12}`). [VPS + local disk + S3](examples/gfs-three-workers.json) uses a primary and two `replicaOf` jobs. Each destination worker pulls the same trusted point via `restic copy`, with a separate repository ID, credentials and retention calendar. Check the same-point count in **Надёжность** and test each destination independently.

After a full `verify` and catalogue sync, the Hub selects the union of latest points and non-empty UTC periods (ISO weeks; `yearly` is optional). Owner minimums and the newest tested point also apply. Selection is not deletion: `last: 1` does not cap physical storage. Replicas coalesce missed intervals to the latest trusted point. See [worker settings, limits and examples](docs/retention.md) before enabling transfers.

## Projects and agent configuration

One Hub serves multiple projects. [Register each additional project](docs/operations.md#второй-проект-на-том-же-hub) once with `project-init`. Keep each project's worker identity, repository credentials and agent token separate. Place [`backup-hub.json`](examples/backup-hub.json) in the application repository. The file contains resource names and schedules, never credentials.

The agent calls `projects_list`, checks `capabilities` and `status` for the requested project, then sends the entire declaration to `project_preview`. For intended changes it calls `project_apply` with the original `manifest` and the top-level `expectedRevision` string. All listed jobs are validated and saved together. Omitted jobs keep running. Wait for each worker's acknowledgment and verify the first restore. [Project contract and examples](docs/projects.md).

For the local example above, inspect the same job as a project declaration.

```sh
bhctl projects
bhctl --project studio project-preview examples/backup-hub.json
```

Call `projects_list` and `summary` with `{}`: neither MCP tool accepts `project`. With multi-project credentials, select the project on every project-scoped call using `--project` in the CLI, `project` in MCP or `X-Backup-Project` over HTTP. In MCP preview and apply calls, the declaration itself identifies the project (`manifest.project` or `policy.project` for apply).

## Connect an agent

In the web console, open **Для агента** for a project-specific handoff and download the existing declaration as `backup-hub.json`. A project with no jobs starts with the handoff. The console never sends a message to an agent on your behalf.

Launch the local MCP server over stdio from a trusted client. Use the absolute path to `.build/backup-hub` as the executable. Pass `mcp`, `--config` and the absolute path to `agent/client.json` as arguments. For routine operations the agent only needs the `agent` directory.

```sh
.build/backup-hub mcp --config .runtime/studio/agent/client.json
```

The [backup-hub skill](skills/backup-hub/SKILL.md) includes [GFS and replica examples](skills/backup-hub/references/retention.md) and a [diagnostics and incident guide](skills/backup-hub/references/diagnostics.md). For Codex, copy the entire `skills/backup-hub` directory to your chosen project or user skills directory. Configure the MCP connection and grant client access separately. The running Hub serves the [OpenAPI 3.1 contract](internal/hub/openapi.json) at `GET /openapi.json`. List commands with `.build/backup-hub --help`.

## Scope of the first version

- One active Hub, one local SQLite database per process and one executor per worker. Snapshot data travels directly between worker and repository. Policies and reports synchronize after reconnection.
- Sources include file directories and a logical export of one PostgreSQL database. Provide a consistent snapshot for related files that can change during a backup. PostgreSQL point-in-time recovery requires a separate WAL strategy.
- Targets include local disks or NAS, S3 over HTTPS, rest-server over HTTPS and SFTP. The API cannot delete history. `retentionRef` points to the owner's policy. The service does not prune snapshots automatically.
- Restores go to fresh test or recovery targets. The owner controls production cutover. An independent monitor can report missed backups when the Hub is down.

## Guides

- [Approved v0.2 plan](docs/architecture/backup-hub-v0.2.md) and [implementation decision](docs/adr/0002-architecture.md). The plan retains its original wording.
- [Installation, storage, PostgreSQL and Telegram](docs/operations.md)
- [Recovery, node loss and emergency kit](docs/recovery.md)
- [Agent guide to preparing a VPS](skills/backup-hub/references/secure-vps.md)

## Development

`make setup` downloads pinned versions of Go 1.27.5, restic 0.20.0 and rest-server 0.15.0 into `.tools`, checks their digests, downloads Go modules and runs `npm ci`. `make build` builds the React console with Vite and embeds it in `.build/backup-hub`. The packaged Hub and MCP server run without Node.js. Workers require restic in `PATH` and the PostgreSQL client tools for database operations.

| Command | Checks |
|---|---|
| `make hooks` | After `make setup`, dispatch to the active worktree. Preserve unrelated hooks. Only with approval for the legacy native symlink: `MIGRATE_HOOK=1 make hooks` |
| `git hook run pre-commit` | Run the hook without creating a commit |
| `make lint` | gofmt, go vet and TypeScript |
| `make test-fast` | Short Go suite and console tests without external services |
| `make test` | Go race detector, Node, real restic and isolated integration tests |
| `make test-storage` | HTTPS rest-server, user isolation, deletion denial and restore |
| `make test-postgres` | Disposable offline PostgreSQL container, emergency recovery, interrupted dump and full volume |
| `make test-compose` | Image build, project backup, container replacement and recovery in a temporary Compose project |
| `make test-k3s` | Same drill on a disposable k3s cluster. Requires k3d and kubectl, runs separately from CI |
| `make verify` | Static checks, full tests, build, demo, standby restore and the Compose drill |

The GitHub Actions `verify` job runs `make setup` and `make verify` for pull requests and pushes to `main` and `release/**`. See [AGENTS.md](AGENTS.md) for project rules and [DEPLOYMENT.md](DEPLOYMENT.md) for environment status.
