import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  choices,
  period,
  freshness,
  size,
  age,
  tested,
  workerOnline,
  taskStatus,
  elapsed,
} from '../src/data.ts'

test('task attention separates freshness, connectivity, pending policies and incidents', () => {
  const now = '2026-12-26T12:00:00Z'
  const plan = { name: 'docs', workerId: 'worker', revision: 1, ackRevision: 1, maxRecoveryPointAge: 'PT2H' }
  const backup = { state: 'succeeded', snapshotId: 'known', dataAt: now }
  const ok = {
    now,
    latest: { docs: { backup } },
    workers: [{ workerId: 'worker', lastSeen: now }],
    offlineAfterSeconds: 120,
    runs: [],
    incidents: [],
  }
  assert.equal(taskStatus(ok, plan).attention, false)
  assert.equal(taskStatus({ ...ok, latest: {} }, plan).attention, true)
  assert.equal(taskStatus({ ...ok, workers: [] }, plan).online, false)
  assert.equal(taskStatus(ok, { ...plan, revision: 2 }).pending, true)
  assert.equal(taskStatus({ ...ok, incidents: [{ subject: 'docs', kind: 'worker' }] }, plan).attention, false)
  assert.equal(taskStatus({ ...ok, incidents: [{ subject: 'docs', kind: 'test' }] }, plan).attention, true)
  assert.equal(
    taskStatus({ ...ok, incidents: [{ subject: 'docs', kind: 'test', closed: now }] }, plan).attention,
    false,
  )
  const job = { policy: 'docs', kind: 'backup', state: 'queued' }
  assert.equal(taskStatus({ ...ok, runs: [job] }, plan).activeRun, job)
  assert.equal(taskStatus({ ...ok, runs: [{ ...job, kind: 'test' }] }, plan).activeRun, undefined)
})

test('run duration only describes measured operations', () => {
  const startedAt = '2026-12-26T12:01:00Z'
  assert.equal(elapsed({ startedAt }), '—')
  assert.equal(elapsed({ startedAt, finishedAt: '2026-12-26T12:00:00Z' }), '—')
  assert.equal(elapsed({ startedAt, finishedAt: '2026-12-26T12:01:00.300Z' }), '< 1 с')
  assert.equal(elapsed({ startedAt, finishedAt: '2026-12-26T12:01:18Z' }), '18 с')
})

test('displays only confirmed points within the recovery window', () => {
  const backup = { state: 'succeeded', snapshotId: '123', dataAt: '2026-01-01T00:00:00Z' }
  const overview = { now: '2026-01-01T08:00:00Z', latest: { shop: { backup } } }
  const plan = { name: 'shop', maxRecoveryPointAge: 'PT8H' }
  assert.equal(freshness(overview, plan), 'fresh')
  overview.now = '2026-01-01T08:00:01Z'
  assert.equal(freshness(overview, plan), 'stale')
  backup.state = 'partial'
  assert.equal(freshness(overview, plan), 'missing')
  assert.equal(freshness(overview, { ...plan, name: 'other' }), 'missing')
})
test('only offers matching repositories and sources across workers', () => {
  const r = { sourceRef: 'one', repositoryId: 'a', repositoryRef: 'backup' }
  const grant = { ...r, targets: [{ ref: 'target', purpose: 'recovery' }] }
  const w = {
    workerId: 'worker',
    lastSeen: '2026-01-01T08:00:00Z',
    grants: [grant, { ...grant, sourceRef: 'two' }, { ...grant, repositoryId: 'b' }],
  }
  const list = choices({ now: '2026-01-01T08:02:01Z', workers: [w], offlineAfterSeconds: 120 }, r)
  assert.deepEqual(list, [{ ref: 'target', workerId: 'worker', purpose: 'recovery', online: false }])
})
test('time periods, clock skew and units', () => {
  assert.equal(period('PT30M'), 1800)
  assert.equal(period('P7D'), 604800)
  assert(Number.isNaN(period('P1M')))
  assert.equal(size(1024), '1 КиБ')
  assert.equal(age('2026-01-01', '2026-01-02'), 'Часы расходятся')
})
test('a successful drill only covers its exact snapshot and repository', () => {
  const backup = { snapshotId: 's1', repositoryId: 'v1', state: 'succeeded' }
  const drill = { ...backup }
  const data = { latest: { docs: { backup, test: drill } } }
  const plan = { name: 'docs' }
  assert.equal(tested(data, plan), true)
  for (const patch of [{ repositoryId: 'v2' }, { snapshotId: 's2' }, { state: 'failed' }]) {
    data.latest.docs.test = { ...drill, ...patch }
    assert.equal(tested(data, plan), false)
  }
})
test('restore selection excludes incompatible source types and detects clock skew', () => {
  const r = { policy: 'docs', sourceRef: 'one', repositoryId: 'a', repositoryRef: 'vault' }
  const w = {
    workerId: 'standby',
    lastSeen: '2026-01-01T10:00:00Z',
    grants: [{ ...r, sourceKind: 'postgres', targets: [{ ref: 'other', purpose: 'test' }] }],
  }
  const data = {
    now: '2026-01-01T09:00:00Z',
    offlineAfterSeconds: 120,
    policies: [{ name: 'docs', sourceKind: 'files' }],
    workers: [w],
  }
  assert.equal(workerOnline(data, w), false)
  assert.deepEqual(choices(data, r), [])
})
