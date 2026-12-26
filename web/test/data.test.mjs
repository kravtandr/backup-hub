import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  api,
  incidentRows,
  projectFiles,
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
import { readFileSync } from 'node:fs'

test('agent declaration round trip excludes execution details and only contains the selected project', () => {
  const example = JSON.parse(readFileSync(new URL('../../examples/backup-hub.json', import.meta.url), 'utf8'))
  const [job] = example.policies
  const p = {
    ...job,
    project: example.project,
    workerId: 'internal',
    repositoryId: 'hidden',
    revision: 5,
    ackRevision: 3,
    unknownField: 'hidden',
    restoreTest: { ...job.restoreTest, secret: 'not-exported' },
  }
  const files = projectFiles({ project: example.project, policies: [p] })
  assert.equal(files.length, 1)
  assert.deepEqual(JSON.parse(files[0]), example)
  assert.deepEqual(projectFiles({ project: 'studio', policies: [] }), [])
  assert.throws(() => projectFiles({ project: 'shop', policies: [p] }), { code: 'PROJECT_MISMATCH' })
  const policies = Array.from({ length: 129 }, (_, i) => ({
    ...p,
    name: 'task-' + i,
    sourceRef: 'source-' + i,
  }))
  const chunks = projectFiles({ project: 'studio', policies }).map((v) => JSON.parse(v))
  assert.deepEqual(
    chunks.map((f) => f.policies.length),
    [128, 1],
  )
  assert.equal(chunks[1].policies[0].name, 'task-128')
})

test('each client selects its own project and rejects a stale status response', async (t) => {
  const seen = []
  t.mock.method(globalThis, 'fetch', async (path, options) => {
    const project = options.headers['X-Backup-Project']
    seen.push({ path, project })
    if (path === '/v1/projects')
      return Response.json({ projects: ['shop', 'studio'], defaultProject: 'studio' })
    return Response.json({ project: project === 'revoked' ? 'studio' : project })
  })
  const none = api('', () => {}, '')
  assert.equal((await none('projects')).defaultProject, 'studio')
  await assert.rejects(none('status'), { code: 'PROJECT_REQUIRED' })
  const shop = api('', () => {}, 'shop'),
    studio = api('', () => {}, 'studio')
  const results = await Promise.all([
    shop('status'),
    studio('status'),
    shop('runs', 'POST', {}, { 'X-Backup-Project': 'studio' }),
  ])
  assert.deepEqual(
    results.map((x) => x.project),
    ['shop', 'studio', 'shop'],
  )
  assert.deepEqual(
    seen.map((x) => x.project),
    [undefined, 'shop', 'studio', 'shop'],
  )
  await assert.rejects(api('', () => {}, 'revoked')('status'), { code: 'PROJECT_MISMATCH' })
})

test('equal source aliases never allow restore targets from another project', () => {
  const match = { sourceRef: 'docs', repositoryId: 'repo', repositoryRef: 'vault' }
  const run = { ...match, project: 'shop', policy: 'docs' }
  const state = {
    project: 'shop',
    workers: [
      { workerId: 'worker', project: 'studio', grants: [{ ...match, targets: [{ ref: 'target' }] }] },
    ],
  }
  assert.deepEqual(choices(state, run), [])
  state.workers[0].project = 'shop'
  assert.deepEqual(choices(state, { ...run, project: 'studio' }), [])
})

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

test('per-snapshot evidence survives a later drill of a different backup', () => {
  const backup = { snapshotId: 'second', state: 'succeeded', testedAt: '2026-01-01T00:00:00Z' }
  const latest = { docs: { backup, test: { snapshotId: 'first', state: 'succeeded' } } }
  assert.equal(tested({ latest }, { name: 'docs' }), true)
  delete backup.testedAt
  assert.equal(tested({ latest }, { name: 'docs' }), false)
})

test('recovery uses a conservative age and explicit UTC across a repeated hour', async () => {
  const { utc } = await import('../src/data.ts')
  const backup = {
    snapshotId: 's', state: 'succeeded', dataAt: '2026-10-25T02:04:00+02:00',
    recoveryPointAt: '2026-10-25T00:00:00Z',
  }
  assert.equal(utc(backup.dataAt), '2026-10-25 00:04:00 UTC')
  assert.equal(utc('2026-10-25T02:04:00+01:00'), '2026-10-25 01:04:00 UTC')
  assert.equal(utc('not a date'), '—')
  const data = { now: '2026-10-25T00:31:00Z', latest: { docs: { backup } } }
  assert.equal(freshness(data, { name: 'docs', maxRecoveryPointAge: 'PT30M' }), 'stale')
})

test('run detail survives timeline eviction, stops at completion and rejects late or foreign results', async () => {
  const { refreshRun } = await import('../src/data.ts')
  const controller = new AbortController()
  const pending = { project: 'shop', id: 'original', state: 'queued' }
  const recent = Array.from({ length: 101 }, (_, i) => ({ ...pending, id: String(i) }))
  assert.equal(recent.find((r) => r.id === pending.id), undefined)
  let calls = 0
  const update = async (path) => {
    assert.equal(path, 'runs/original')
    return { ...pending, state: ++calls === 1 ? 'running' : 'succeeded' }
  }
  let row = pending
  for (const state of ['running', 'succeeded', 'succeeded']) {
    row = await refreshRun(update, row, controller.signal)
    assert.equal(row.state, state)
  }
  assert.equal(calls, 2)
  await assert.rejects(refreshRun(async () => ({ ...pending, project: 'other' }), pending, controller.signal), { code: 'PROJECT_MISMATCH' })
  const inFlight = refreshRun(update, pending, controller.signal)
  controller.abort()
  await assert.rejects(inFlight, { name: 'AbortError' })
})

test('old active incidents stay visible without changing the history cursor', () => {
  const page = Array.from({ length: 500 }, (_, i) => ({ id: String(i), closed: '2026-01-01' }))
  const active = [{ id: 'old' }, { id: '1' }, { id: '2' }]
  delete page[1].closed
  const rows = incidentRows(active, page, true)
  assert.deepEqual(rows.slice(0, 2).map((i) => i.id), ['old', '1'])
  assert.equal(rows.length, 501)
  assert.equal(new Set(rows.map((i) => i.id)).size, rows.length)
  assert.equal(rows.find((i) => i.id === '2').closed, '2026-01-01')
  assert.equal(incidentRows(active, page, false), page)
  assert.equal(page.length, 500)
  assert.equal(page.at(-1).id, '499')
})
