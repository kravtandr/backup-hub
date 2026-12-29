# Deployment runbook for Backup Hub

**Overall runbook state:** READY

`N/A` means no deployment environment exists; `READY` means all applicable
sections are complete; `BLOCKED` means at least one is incomplete. Record
this summary in `AGENTS.md`. It describes documentation, not permission.
Assess each deployment against its own section: a blocker confined to a
different target does not block this one.

## Targets

- Dev and staging: N/A. Loopback demos, Compose and disposable k3d are tests only.
- Production: **READY** for a first installation on the single owner-designated
  Ubuntu amd64 VPS, k3s context `backup-hub-prod`, namespace `backup-hub`.
  Resolve the SSH destination and pinned host key from the owner's private
  inventory, never from a default kubeconfig or this public repository.
  Only the synthetic `studio` / `worker-one` / `documents` installation is
  in scope. No live sources, external storage, Ingress or traffic changes
  during installation. A local vault is not protection against the loss of this VPS.
- Production console: **READY** only for the separate, opt-in first HTTPS
  publication below on that already accepted installation. This does not
  designate any application server as a Backup Hub deployment target.

## Production gates for the initial installation

1. Require an explicit request for this target. Confirm SSH identity and
   privilege, emergency console/MFA status, host resources, active services,
   port and subnet conflicts, disk, clock, and absence of an existing cluster
   or install. Follow the [VPS checklist](skills/backup-hub/references/secure-vps.md).
   Do not alter SSH, existing firewall rules, swap or other services.
2. Use the exact approved `main` SHA with successful GitHub `verify`
   (including `make setup` and `make verify`), and compare the checked-out
   tree. Run `make test-k3s` on a trusted disposable local Docker environment
   with k3d and kubectl before the initial install. Follow the
   [container guide](docs/containers.md#k3s) with the exact revision's sources.
   Build the linux/amd64 image locally, check `--help` and restic, save the
   image and verify SHA-256 at both ends. Verify the k3s binary against the
   upstream release. Never substitute `latest`.
3. Present host, role, revision, image digest, k3s version, changes, commands,
   verification evidence, limitations and rollback. Obtain **separate explicit
   approval** for this deployment before making any remote changes. Stop on
   drift or missing prerequisites. Do not publish credentials or IPs in Git.

## First installation only

- Keep an authenticated SSH session open. Check a second independent session.
  Before touching the network, prove a transient systemd timer works and arm
  a timed stop of the new, not-yet-enabled k3s service. If neither provider
  recovery nor a verified fallback is available, stop. Use a private staging
  directory, `umask 077`, and verify that each new path is unused.
- Install the verified binary as `/usr/local/bin/k3s`. Use a new systemd unit
  with `ExecStartPre` checking the uplink and loading a syntax-checked,
  dedicated nftables guard before every start. Block external Kubernetes,
  pod, service, overlay and NodePort traffic before DNAT; preserve SSH and
  unrelated rules. Run `k3s server --write-kubeconfig-name=backup-hub-prod
  --write-kubeconfig-mode=0600 --secrets-encryption
  --disable=traefik,servicelb,metrics-server --flannel-backend=host-gw
  --kubelet-arg=fail-swap-on=false --prefer-bundled-bin` on this single node.
  Check `systemd-analyze verify`, `systemctl daemon-reload` and
  `systemctl start k3s`. Before disarming the timer and running `systemctl
  enable k3s`, check fresh SSH, guard, API isolation, Secret encryption,
  Ready node, CoreDNS and `local-path`. Never export the admin kubeconfig.
- On the host, import the archive with `k3s ctr images import --no-unpack`
  and tag that exact revision as `docker.io/library/backup-hub:local` only
  if unused. Check the digest and architecture. Generate one new private
  operator kit off-host using `BH_IMAGE` and `BH_DIR` with `bash deploy/init.sh
  k3s`. Protect the kit separately; escrow the signing key offline. Transfer
  only the Hub and worker inputs, registrations, synthetic fixture and **empty**
  vault over verified SSH to private temporary storage in `/run`. Never send
  the authority or client tokens. Remove only this transient staging copy on
  exit. Do not regenerate the kit or re-seed on failure.
- On the VPS use only `/etc/rancher/k3s/k3s.yaml`, a `kubectl` entry point
  for the installed k3s, and `BH_DIR` pointing at the staging directory.
  Verify the context and run `bash deploy/k3s/install.sh backup-hub-prod
  backup-hub` once. Set reclaim policy `Retain` only on the three newly
  bound PVs after validating the claim references. No namespace reuse.

## Acceptance and rollback

- Check both rollouts, non-root roles, three Bound claims, NetworkPolicies,
  ClusterIP only and no exposed API or console. From the operator host tunnel
  to `k3s kubectl --context backup-hub-prod -n backup-hub port-forward
  --address 127.0.0.1 service/backup-hub 8443:8443` over loopback-only SSH
  forwarding. Verify the issued CA, `/healthz`, `/readyz`, unauthenticated
  rejection, agent projects and worker enrollment.
- With explicit approval for the synthetic schedule, use the project agent
  and the [first backup procedure](docs/containers.md#первый-бэкап-по-контракту)
  for `examples/backup-hub.json` only. Require matching revision, a trusted
  snapshot, successful sandbox restore of that ID, full verify and catalog
  reconciliation. Record results and any missed checks, never tokens.
- Stop on error, preserve evidence and protect existing data. Before cluster
  acceptance, let the timer stop k3s or stop the new service manually; keep
  its guard in place. After deployment, for an unsafe first rollout with
  no previous image, suspend **only new** deployments with
  `k3s kubectl --context backup-hub-prod -n backup-hub scale
  deployment/backup-worker deployment/backup-hub --replicas=0` after checking
  operations. Check quiescence and SSH. Do not uninstall k3s, delete the
  namespace, PVCs, PVs, Secrets or snapshots, or switch production traffic.
  Reconcile partial state with the owner. Updates require a new approved plan
  with a verified export, prior image and compatible configuration.

## Separate production gate: first browser-only HTTPS publication

This is an additive endpoint on an unused port, never a change to existing
traffic. See [ADR-0008](docs/adr/0008-console-edge.md). Do not repeat the
installation, change the Hub, worker, existing firewall, SSH or DNS, or use
this plan to update an existing proxy.

1. Require an explicit request. Use the private inventory and pinned SSH host
   key. Check a second administrative session, the recovery route, DNS A/AAAA,
   CAA, clock, port availability (including hostPorts), resources and k3s
   identity. Require the accepted cluster, both healthy deployments, encrypted
   Secrets and the private tunnel. Match the live image ID to the verified
   `main` build and successful GitHub `verify` on that exact revision.
2. Use the private operator kit's `https/console.json`, not a public DNS name
   or host IP stored in Git. Check the manifest SHA-256, exact Traefik image
   digest and upstream CA against the kit. Test both images with synthetic
   certificates in an isolated Docker network. Check assets, authenticated
   reads, rejection of unauthenticated requests, worker and internal paths.
   Require no existing console resources. For commands below, on the approved
   server use `k() { k3s kubectl --context backup-hub-prod -n backup-hub "$@"; }`.
   Stream the manifest over pinned SSH to `k create --dry-run=server
   --validate=strict -f -`. Check the two additive NetworkPolicies, immutable
   ConfigMap, new empty ACME PVC and single non-root Deployment.
3. Present target, revision, image and manifest digests, commands, exposure,
   ACME terms and public certificate transparency, test results and rollback.
   Get **separate explicit production approval**, including the certificate
   agreement. Stop on drift. Keep a second SSH session and a tested fallback.
   Arm a transient systemd timer for the rollback command before publication.
4. Stream the same verified bytes to `k create --validate=strict -f -` once.
   Verify the new PV's claim name `backup-console-acme`, namespace and UID,
   then patch only that PV to `Retain`. Check `k rollout status
   deployment/backup-console --timeout=180s`. No private Hub key or client
   credential belongs at the proxy. Never read or log the ACME file contents.
5. From outside require the trusted chain, matching DNS name and expiry,
   browser assets and security headers, 401 for console API calls without a
   token, 404 for worker paths, metrics, probes and other private routes.
   Verify the ACME file is non-empty and mode 0600, the correct running image,
   private Hub readiness and worker heartbeat, prior volumes and SSH. Only
   then cancel the timer. Monitor expiry externally; issuance is not proof
   of future renewal.
6. On failure run `k scale deployment/backup-console --replicas=0` **only**
   for the just-created proxy. Verify the endpoint closes and the private
   path and worker remain available. Keep all volumes, certificates, app
   deployments and backup history. Never revoke or reissue in a loop.

## Production: dedicated backup link (first installation only) — READY

This is a separate, opt-in infrastructure target, not permission to enroll
workers, access application data or replace an existing VPN. Use only the
owner's pinned production source (`selectel`, local single-node k3s `default`)
and vault (`backup-hub`, `backup-hub-prod`) inventory entries. Neither the
operator's default kubeconfig nor dev is in scope. See
[ADR-0009](docs/adr/0009-private-backup-link.md).

1. Verify both SSH host keys, Ubuntu amd64, time, TUN, MFA console access,
   per-host interfaces, forwarding, NAT, uplinks, routes, SSH, applications,
   cluster health, peer-only addresses and unused ports. Stop on drift. Match
   the running Hub to the CI-verified build. Use the offline operator's
   `sel-production/link` bundles only. Verify upstream version, Go checksum
   database and module checksums, CLI release SHA-256, local two-container
   AmneziaWG exchange, script syntax and `nft --check --file -` for each host.
2. Present both targets, exact artifacts and hashes, measures, installation,
   acceptance and rollback. Obtain separate explicit approval before writes.
   Check two independent SSH sessions and a read-only `systemd-run --on-active`
   timer per host. Use only new paths. Keep existing services and rules intact.
3. Over pinned SSH, stage each approved `link.tar` in new root-only `/opt/bh-link`,
   check the remote digest before extraction, versions, `nft -c -f guard.nft`
   and `systemd-analyze verify ./bh-link.service`. Install just that new unit,
   `systemctl daemon-reload`, `./enroll new` on each node, exchange public keys
   only via `./enroll peer` on stdin. No private key leaves its host.
4. Arm a transient `systemd-run --unit=bh-link-return --on-active=10m
   /opt/bh-link/revert` on both; `systemctl start bh-link.service` on the vault
   then the source. Verify fresh handshakes, communication, peer routes,
   filters, unchanged default paths, existing VPN, SSH, workloads, Hub and
   public TLS. Only then enable both units and cancel both timers. Stop on
   any regression. No forwarding of other traffic, kernel installation,
   reboot, DNS or provider firewall changes.
5. Before onboarding any workloads the rollback is `/opt/bh-link/revert`
   on both nodes: stop/disable only the new service, remove only its own
   unchanged `inet bh_link` table after checking the interface has gone.
   Confirm baseline. Never delete keys, history or unrelated configuration.
   Once workloads depend on this link do not remove its fail-closed guards.

## Production: first empty S3 repositories only — READY

This is a separate storage-owner operation for the designated private Selectel
bucket, not a Hub rollout or permission to copy application data. Resolve the
project, bucket, region, HTTPS endpoint, three prefixes and policy fingerprints
from the private operator kit. Never put credentials in Git. No bucket creation,
changes to versioning, object expiry or Object Lock, application keys, live
sources, workers, schedules or other buckets are in scope.

1. Verify the pinned restic build and reviewed operator bundle. Rehearse v2
   initialization, reopening and read-only checks for three empty repositories
   on a disposable HTTPS fixture, including policy drift and prior-state guards.
   From the kit run `python3 -I -B bootstrap.py preflight "$RESTIC_BIN"` on the
   operator Mac with the absolute path to that build. Require distinct setup and
   writer identities, expected region, versioning enabled, exact initial policy
   including the owner's access, no objects, versions, delete markers, local
   records or pre-existing restic passwords. Writer listing must succeed only
   under approved prefixes; check denial of root listing and policy reads.
2. Present the exact target, artifact digests, command, evidence, storage of
   passwords and rollback. Obtain separate explicit approval for initialization
   **and** removal of the temporary config/key grant. Exclude concurrent writers
   and policy edits: replacing the S3 policy is not a compare-and-swap.
3. Check bundle digests again. Run `python3 -I -B bootstrap.py initialize-approved
   "$RESTIC_BIN"` once. Require a fresh preflight and three distinct random
   passwords stored and read back in the operator's Keychain before any S3 write.
   Use only the writer for `restic init --repository-version 2` per empty prefix.
   Check `restic --no-lock cat config` against each distinct full ID and require
   empty snapshot lists. Preserve IDs in the private kit.
4. Require exactly one config and one key per prefix, no hidden versions or
   markers. Save and re-read the current policy. On an exact match only, use the
   setup identity for one `PutBucketPolicy` removing only `BhInitializeOnly`.
   Verify the resulting policy, owner, versioning, denied scope and unchanged
   object versions. Reopen with the writer, verify IDs, empty snapshot lists and
   `restic --no-lock check --read-data`. Require separate offline password/ID
   escrow and owner revocation of the temporary setup key before onboarding.
5. On failure or uncertain response stop. Never retry initialization or a
   policy write blindly. Preserve Keychain entries, object versions, IDs and
   the original policy. Leave workers disconnected; reconcile via read-only
   checks with the owner. For containment have the owner revoke the dedicated
   writer key, not a shared application credential. Never delete repository
   objects, re-grant temporary access or claim this is a backup or restore test.

## Production: first private primary storage and sources — READY

Two separate opt-in stages for the single-node pair in ADR-0009 and
[ADR-0010](docs/adr/0010-primary-vault.md). Neither enrolls an S3 or home
worker. Do not distribute S3 credentials or activate replicas. The S3 gates,
including independent escrow, setup-key revocation and isolation from shared
application access, still apply before S3 onboarding.

### Common gates (each stage)

- Use only the owner's pinned inventory, local privileged k3s kubeconfig on
  each host, explicit `backup-hub-prod` (vault) and `default` (source) contexts,
  cluster IDs, verified backup link, emergency access, two SSH sessions and
  known private paths. Check clock, node readiness, app and previous backup
  health, available memory and disk, identities and absence of name collisions.
- Match the Hub binary to the CI-verified main build. Run `make verify`,
  `git hook run pre-commit` and `make test-k3s` locally. Check the exact
  operator images, checksums at both ends and isolated synthetic tests. Never
  treat emulation as evidence for the native SQLite export. Validate new
  resources with `kubectl create --dry-run=server --validate=strict` after
  namespace creation and before use. Stop on drift, errors or uncertainty.
- For **each** stage present scope, revision, digests, commands, evidence,
  service impact, limitations and rollback and obtain separate explicit owner
  approval before writes. Use only new resources except for the approved
  additive registration and Hub restart in stage B. Use private staging and
  `umask 077`. Do not change existing app workloads, SSH, VPN, public proxy,
  storage history or traffic. Never transfer a CA signing key or client token.

### A. Vault and native drill, no application data

1. Run the reviewed private kit's `bash vault-phase/start-vault` from the
   operator workspace. Import only verified images with `k3s ctr images import
   --no-unpack`. Create a dedicated `bh-vault-v1` namespace, deny-all network
   policy and one non-root `bh-drill` Job without credentials, service account
   token or persistent storage. Require four native amd64 WAL/rollback-journal
   fixture round trips with full read, restore, attachment and stale-data
   checks. No production storage writes until all pass.
2. Only on fresh unused paths, generate separate credentials and encrypted
   restic v2 repositories per source, record all IDs and confirm reopening.
   Send only encrypted empty repositories and bcrypt authentication records to
   the vault. Generate the TLS key on the vault. Require encrypted k3s Secrets,
   bound local PV/PVC with `Retain`, private append-only rest-server, no public
   service or host networking. Check disk usage and reserve separately.
3. Use `systemd-analyze verify` before installing only the two dedicated socket
   pairs. Check ClusterIPs, bind to the exact AmneziaWG address and interface,
   `systemctl daemon-reload`, start, test private TLS from the source, verify
   unauthenticated denial and exact repository IDs, then enable. Recheck Hub,
   public TLS, SSH, VPN and applications. Secure the independent recovery kit.
4. Roll back before onboarding by stopping and disabling only these new socket
   pairs, stopping their proxy services and scaling `deployment/bh-rest` in
   `bh-vault-v1` to zero. Preserve the namespace, credentials, manifests, PV,
   PVC and repository data. Never rerun initialization after a partial result.

### B. Register one production source worker and first three points

1. Require accepted A, a separate encrypted recovery copy of its IDs and
   passwords, verified service/volume bindings and a fresh private Hub export
   (`backup-hub export-state` with a new directory, verify SQLite and retain
   encrypted off-host). Check `ctl projects`, registrations, previous healthy
   runs, original configuration, image and rollback path. No active operations
   during Hub restart. Use `backup-hub project-init` beside the offline CA,
   not the public proxy. Send only the new registration to the Hub.
2. Check the exact read-only sources, pinned node and claims, available memory
   and isolated target on the source. Use an additive local-only Service for
   the same PostgreSQL pod, a dedicated local socket, restricted export login,
   separate isolated restore Deployment with egress denied, read-only file
   mounts and private node-held worker credentials. Workloads must not mount
   Kubernetes tokens or the host's kubeconfig. Verify endpoint locality,
   isolation and credentials. Use `kubectl create` for the new resources.
3. After explicit approval for the brief interruption, add just the project's
   registration with a version-guarded `kubectl patch` of `backup-projects`.
   Wait for projection, then `kubectl rollout restart deployment/backup-hub`
   and verify readiness, original project and worker. Check `doctor --probe`,
   `ctl projects`, `capabilities`, `status` and `project-preview`. Accept only
   the three reviewed primaries. Apply only with the returned revision, check
   acknowledgements, first trusted backup, exact-ID test restore, `verify`,
   catalog, freshness and incidents per the Backup Hub skill. Do not duplicate
   a scheduled or uncertain operation. No retention deletion or cutover.
4. On failure stop new scheduling at the source first: scale the new worker
   to zero, confirm quiescence, disable the dedicated login if necessary,
   stop the new socket and isolated restore Deployment. Never drop existing
   databases or roles. If registration is unsafe, restore only the unchanged
   pre-addition registration set using a guarded patch and restart Hub with
   the same image. Preserve state, application schedules, identities and all
   copies. Do not roll back through a stale Hub database.

## Production: first S3 replica from an accepted primary — READY

Separate opt-in target on the accepted vault (`backup-hub-prod`), namespace
`bh-s3-v1`, and only the three already initialized prefixes of the owner's
private Selectel bucket. See [ADR-0011](docs/adr/0011-selectel-replica.md).
No new source reads, home worker, bucket policy writes, object expiry,
repository initialization, key revocation or application changes in this
stage. The storage owner handles identity changes separately.

1. Apply the common gates above. Require accepted A and B, independent
   recovery escrow for both sets of full IDs and passwords, owner-confirmed
   storage and read costs, active versioning, no expiry, the reviewed writer
   policy without initialization rights, and **revocation of the temporary
   setup key**. Check the live application including scheduled consumers
   uses a separate identity and cannot read the destination. A retained
   administrator credential is not application isolation if still deployed;
   disclose residual access and stop if isolation is uncertain. No other
   writes or administration during enrollment. Verify primary freshness,
   acknowledgements, no missing snapshots or active operations, private
   routes, pinned images, DNS, TLS, resources, clock and rollback access.
2. From the private kit run `bash s3-phase/replication/run check`. Rehearse
   the three bindings, `restic copy`, exact-ID test restores, full catalogs,
   duplicate suppression and guarded registration rollback on synthetic
   data. Present the exact command and manifest digest, service impact,
   limits, checks and rollback. Obtain **separate explicit approval** for
   the short Hub restart, new resources, credentials and first transfers.
3. Run `APPROVED_S3_SHA256=<approved digest> bash s3-phase/replication/run
   activate` once. Repeat preflight. Validate the six pinned IDs, still-empty
   destinations and denied writer scope. Keep a verified encrypted export
   of Hub state and project registrations off-host. Use `backup-hub enroll`
   beside the offline CA. Keep the agent and original worker unchanged.
   Install only the new namespace, retained local state, private credentials,
   isolated test PostgreSQL and replica worker. Default-deny networking;
   add the two narrowly scoped ingress rules on the existing services and
   restrict worker egress to those services and the reviewed S3 destination.
   No public listeners. Check server dry runs and actual resources.
4. In a quiet window patch only `hub.json` in the `backup-hub` Secret,
   guarded by identity, content and resource version. Add only the worker
   registration. Check projection, restart only Hub on the same image, verify
   both existing projects, public HTTPS and all original grants. Check the
   new worker with `doctor --probe` and `capabilities`. Preview and apply only
   the three new `replicaOf` tasks using the returned revision. Never replay
   an uncertain apply. Check all six acknowledgements, exact origin receipts,
   two confirmations per primary, test restores by destination snapshot ID,
   temporary data cleanup, full reads, catalogs, RPO and open incidents.
   Review the next scheduled cycle separately. A short initial calendar is
   not missing data; do not dismiss other warnings.
5. On failure stop only the new worker and test database, verifying resource
   ownership and quiescence. If enrollment failed before policy submission,
   reverse only the exact guarded addition on an otherwise unchanged Hub
   and restart it if needed. If submission is uncertain or accepted, preserve
   registration and policies for reconciliation. Do not restore a stale Hub
   database, repeat an import or transfer blindly, or remove any resources,
   history or credentials. Report partial state and check primary health.

## Production: existing Hub and storage overview — READY

This **separate update** is for the accepted single-node `backup-hub-prod`
installation above, after primary and S3 acceptance. It is not a new install.
Update only the `backup-hub` Deployment in `backup-hub`, its `hub.json` and
add two isolated samplers for [storage pools](docs/operations.md#storage-pools).
No schema changes, policy writes, new grants, key rotation, traffic changes,
worker updates, storage writes or changes on application hosts. See
[ADR-0012](docs/adr/0012-storage-overview.md).

1. Require the exact clean main tree, GitHub `verify` on that SHA, local
   `make verify`, `git hook run pre-commit` and `make test-k3s`. Build the
   tagged linux/amd64 image from that SHA, test `--help` and restic, record
   the image ID, console hashes, archive SHA-256 and operator manifest digest.
   Rehearse pool readings, failed scans, guarded update and rollback on
   synthetic inputs. Pin the already-installed sampler runtime by image ID.
2. From the private operator kit run `bash dashboard-v1/run check`. Verify
   inventory, SSH host key and independent access, context, node, clock,
   encryption, retained claims, current image, registration and configuration
   hashes, public HTTPS and private TLS. Check both projects, acknowledgements,
   heartbeats, fresh points, 2/2 copies, incidents and a quiet window. Compare
   six repository IDs to the accepted enrollment and check the actual shared
   REST quota. Stop on drift. Present target, revision, digests, exact command,
   evidence, temporary unavailability, list costs, key scope and rollback;
   obtain **separate explicit approval** before remote changes.
3. Run `APPROVED_DASHBOARD_SHA256=<approved digest> caffeinate -i bash
   dashboard-v1/run deploy` from the kit. Repeat checks, use a unique staging
   path, verify bytes before importing with `k3s ctr images import --no-unpack`.
   Preserve the old tag. Require a verified, encrypted off-node `export-state`
   with the database, both registrations and configuration before changing Hub.
   Keep private keys separate. Do not log manifests containing credentials.
4. Use new non-root, tokenless, read-only containers with bounded resources
   in `bh-vault-v1` and `bh-s3-v1`. The first counts filesystem metadata on
   the read-only existing vault without network. The second gets only the
   two existing scoped S3 credential fields (no restic secrets); it uses
   only HTTPS ListObjectsV2 for the three allowed prefixes, no object reads
   or writes. This credential still permits replica writes; restrict egress
   to the pinned S3 destination. Never give either collector access to the
   other's input. Publish only validated aggregates by atomic rename into
   distinct private directories. Mount these directories read-only in Hub.
   Require fresh measurements and server dry runs before the Hub update.
5. Guard every patch with identity, version and preimage checks. Add only
   `storagePools` to `hub.json`, wait for Secret projection, update the exact
   Hub image and mounts together with one Recreate rollout. Verify the running
   binary and configuration, internal readiness, TLS, public asset hashes,
   unauthenticated denials, scoped `summary`, 3/3 fresh points in both pools,
   quota arithmetic, usage-only S3 and the next sample. Confirm original
   plans, workers, recovery points, registrations and retained volumes.
6. On error inspect actual state before any retry. If still our exact change,
   restore the previous `hub.json` **before** the old strict binary, verify
   projection or force a fresh pod via the guarded Deployment reversal. Stop
   only the newly created samplers and verify original health. On concurrent
   edits or uncertain state stop and reconcile with the owner. Never restore
   a stale database, delete backup history or uninstall existing resources.
