# 0006. Reliability evidence and maintenance

Status: accepted

The panel must distinguish a successful write, a trusted recovery point, a readable
repository, an observed catalogue and a tested standby. None proves application
readiness. Extend v1 additively. Upgrade the Hub before workers (strict JSON).
Older workers can still report jobs but do not provide new observations.

* Only local owner configuration enables full repository reads on a schedule,
  standby tests, state exports, reminders and escalation. No new deletion or
  production operation is exposed. Do not infer retention rules from aliases.
* Keep authorization and the local journal on workers. A finite start deadline
  applies to manual operations, not to running jobs. Unknown outcomes are not
  successes. Do not retry uncertain deliveries automatically. Preserve the
  stricter owner review for restores. Reconcile late journal receipts by run ID.
* Workers derive anomalies from durable trusted history before advancing the
  schedule's test candidate or pinging the independent monitor. Preserve the
  original point for explicit review. No remote baseline or SQL inputs.
* Catalogues are scoped to a verified policy and run. Transfer only IDs, in
  acknowledged batches. Never infer absence from a failed or partial list, or
  count unconfirmed repository objects as recovery points. Reconcile incrementally.
* Observations and forecasts are timestamped, not attestations. Only authenticated
  project members can see scoped metrics. Cross-project summaries enumerate
  explicit actor grants. Public readiness is process-local and reveals no data.
* Use the existing private SQLite and restic processes, not another daemon or
  database. Exports reuse the owner command and require an independently
  protected destination. The operator owns capacity, lifecycle and off-site copies.
