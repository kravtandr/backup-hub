# Deployment runbook for Backup Hub

**Overall runbook state:** N/A

`N/A` means no deployment environment exists; `READY` means all applicable
sections are complete; `BLOCKED` means at least one is incomplete. Record
this summary in `AGENTS.md`. It describes documentation, not permission.
Assess each deployment against its own section: a blocker confined to a
different target does not block this one.

No development, staging or production target is configured for this
project. The disposable loopback demo and the isolated test containers
are local checks. They carry no deployment permissions.

The [Compose and k3s instructions](docs/containers.md) describe a new
operator-managed installation and isolated verification. They do not
designate a dev or production target.
