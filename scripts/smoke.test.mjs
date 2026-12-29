import test from 'node:test'
import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { mkdirSync, mkdtempSync, readFileSync, renameSync, rmSync, writeFileSync } from 'node:fs'
import { createInterface } from 'node:readline'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { freePort, request, stop, until } from './smoke-helpers.mjs'

const bin = resolve('.build/backup-hub')

test('demo connects two isolated projects with the same task name', { timeout: 90000 }, async (t) => {
  const demo = spawn(bin, ['demo', '--port', '0'], { stdio: ['ignore', 'pipe', 'inherit'] })
  t.after(() => stop(demo))
  const lines = createInterface({ input: demo.stdout })
  const path = await new Promise((resolve, reject) => {
    lines.on('line', (line) => {
      if (line.startsWith('Temporary CLI')) resolve(line.slice('Temporary CLI'.length).trim())
    })
    demo.once('error', reject)
    demo.once('exit', () => reject(new Error('demo stopped before startup')))
  })
  const cli = (...args) =>
    JSON.parse(
      execFileSync(bin, ['ctl', '--config', path, ...args], {
        encoding: 'utf8',
        timeout: 15000,
        stdio: 'pipe',
      }),
    )
  assert.deepEqual(cli('projects').projects, ['studio', 'shop'])
  assert.throws(
    () => cli('status'),
    (e) => JSON.parse(e.stderr).code === 'PROJECT_REQUIRED',
  )
  assert.deepEqual(cli('summary').map((p) => p.project), ['studio', 'shop'])
  const points = []
  for (const [project, count] of [
    ['studio', 3],
    ['shop', 1],
  ]) {
    const data = await until(() => {
      const state = cli('--project', project, 'status')
      return (
        state.policies.length === count && state.policies.every((p) => state.latest[p.name]?.test) && state
      )
    }, project + ' backups and automatic restores')
    assert.equal(data.project, project)
    assert.equal(data.workers.length, 1)
    assert(data.runs.every((r) => r.project === project))
    const { backup, test: drill } = data.latest.documents
    assert.equal(backup.snapshotId, drill.snapshotId)
    assert.equal(drill.state, 'succeeded')
    assert.equal(backup.testedAt, drill.finishedAt)
    const summary = cli('summary').find((p) => p.project === project)
    assert.equal(summary.workers, 1)
    assert.equal(summary.storage.length, 1)
    const [storage] = summary.storage
    assert.equal(storage.workerId, backup.workerId)
    assert.deepEqual(storage.repositoryRefs, [backup.repositoryRef])
    assert.equal(storage.policies, count)
    assert.equal(storage.fresh, count)
    assert.equal(storage.usage.kind, 'volume')
    assert.equal(storage.usage.stale, false)
    assert(storage.usage.totalBytes > 0)
    assert.equal(storage.usage.usedBytes + storage.usage.availableBytes, storage.usage.totalBytes)
    points.push(backup)
  }
  for (const field of ['snapshotId', 'repositoryId', 'workerId', 'bytes']) {
    assert.notEqual(points[0][field], points[1][field], field)
  }
  assert.throws(
    () => cli('--project', 'shop', 'run', points[0].id),
    (e) => JSON.parse(e.stderr).code === 'NOT_FOUND',
  )
})

test('packaged Hub, console, agent, offline primary and real standby restore', async (t) => {
  const root = mkdtempSync(join(tmpdir(), 'backup-hub-smoke-'))
  const install = join(root, 'private')
  const children = []
  t.after(async () => {
    for (const child of children.reverse()) await stop(child)
    rmSync(root, { recursive: true, force: true })
  })
  const port = await freePort()
  execFileSync(process.execPath, ['examples/local.mjs', install, String(port)], { timeout: 45000 })
  const spare = join(install, 'spare')
  const primary = join(install, 'worker')
  const read = (path) => JSON.parse(readFileSync(path, 'utf8'))
  const worker = read(join(primary, 'worker.json'))
  const registration = execFileSync(
    bin,
    [
      'enroll',
      '--authority',
      join(install, 'authority'),
      '--dir',
      spare,
      '--url',
      worker.url,
      '--project',
      worker.project,
      '--worker',
      'spare',
    ],
    { timeout: 15000, encoding: 'utf8' },
  )
  const hubPath = join(install, 'hub/hub.json')
  const hub = read(hubPath)
  hub.workers.push(JSON.parse(registration))
  writeFileSync(hubPath, JSON.stringify(hub))
  // Only the repository and its separate credential survive the loss of the primary.
  // Use shared test storage outside both workers' private directories.
  renameSync(join(primary, 'repo'), join(install, 'vault'))
  worker.repositories[0].location = '../vault'
  writeFileSync(join(primary, 'worker.json'), JSON.stringify(worker))
  const ca = readFileSync(join(install, 'hub/ca.pem'))
  const cli = (...args) =>
    JSON.parse(
      execFileSync(bin, ['ctl', '--config', join(install, 'agent/client.json'), ...args], {
        timeout: 15000,
        encoding: 'utf8',
      }),
    )
  function start(name, dir) {
    const service = spawn(bin, [name, '--config', join(dir, name + '.json')], {
      stdio: ['ignore', 'ignore', 'inherit'],
    })
    children.push(service)
    return service
  }
  const panel = start('hub', join(install, 'hub'))
  const source = start('worker', primary)
  await until(async () => {
    for (const child of children) assert.equal(child.exitCode, null, 'service stopped before ready')
    try {
      return (await request(port, ca, '/healthz')).status === 200
    } catch (e) {
      if (e.code !== 'ECONNREFUSED') throw e
    }
  }, 'HTTPS')
  assert.equal((await request(port, ca, '/readyz')).status, 200)
  assert.equal((await request(port, ca, '/metrics')).status, 401)
  const page = await request(port, ca, '/')
  assert.equal(page.status, 200)
  const html = page.body.toString('utf8')
  assert.match(html, /rel="icon" href="\/squirrel\.png"/)
  const logo = await request(port, ca, '/squirrel.png')
  assert.equal(logo.status, 200)
  assert.deepEqual(logo.body, readFileSync('web/public/squirrel.png'))
  const assets = Array.from(html.matchAll(/(?:src|href)="(\/assets\/[^"]+)"/g), (m) => m[1])
  assert(assets.some((path) => path.endsWith('.js')) && assets.some((path) => path.endsWith('.css')))
  for (const path of assets) assert.equal((await request(port, ca, path)).status, 200)
  assert.equal((await request(port, ca, '/v1/status')).status, 401)
  await until(() => cli('capabilities').workers[0]?.grants.length, 'worker inventory')
  assert.deepEqual(cli('projects').projects, ['studio'])
  assert.equal(cli('--project', 'studio', 'status').project, 'studio')
  const doctor = JSON.parse(execFileSync(bin, ['doctor', '--config', join(primary, 'worker.json'), '--probe'], {
    timeout: 20000, encoding: 'utf8',
  }))
  for (const check of ['hub_mtls_registration', 'repository_identity_read', 'tls_identity']) {
    assert(doctor.some((r) => r.check === check && r.state === 'pass'))
  }
  const file = 'examples/documents.json'
  const preview = cli('policy-preview', file)
  assert.equal(preview.expectedRevision, 0)
  assert.match(preview.previewToken, /^[a-f0-9]{64}$/)
  assert.throws(() => cli('policy-apply', file, '0'))
  const manifest = 'examples/backup-hub.json'
  const diff = cli('project-preview', manifest)
  assert.equal(diff.project, 'studio')
  assert.equal(diff.changed, true)
  assert.equal(cli('policies').length, 0)
  const applied = cli('project-apply', manifest, diff.expectedRevision)
  const plan = applied.changes[0].next
  assert.equal(plan.revision, 1)
  assert.equal(cli('project-apply', manifest, diff.expectedRevision).changed, false)
  assert.equal(cli('policy-apply', file, preview.previewToken).revision, plan.revision)
  await until(() => cli('policies')[0].ackRevision === plan.revision, 'policy receipt')
  const first = cli('backup', 'documents', 'first-documents')
  assert.equal(cli('backup', 'documents', 'first-documents').id, first.id)
  const latest = await until(() => {
    const last = cli('status').latest.documents
    return last.test && last
  }, 'trial restore')
  assert.equal(latest.backup.id, first.id)
  assert.equal(latest.test.state, 'succeeded')
  assert.equal(latest.test.snapshotId, latest.backup.snapshotId)
  assert.equal(cli('snapshots', 'documents').length, 1)
  assert.equal(cli('snapshots', 'documents')[0].testedAt, latest.test.finishedAt)
  const verify = cli('verify', 'documents', 'read-catalog')
  const evidence = await until(() => {
    const p = cli('reliability').policies[0]
    return p.catalog?.runId === verify.id && p
  }, 'full verification and acknowledged restic catalogue')
  assert.equal(evidence.catalog.matched, 1)
  assert.equal(evidence.catalog.missing, 0)
  assert.equal(evidence.fresh, true)
  assert.equal(typeof evidence.testSeconds, 'number')
  await stop(source)
  assert.equal(source.exitCode, 0)
  renameSync(join(primary, 'repo.secret'), join(spare, 'repo.secret'))
  renameSync(primary, join(root, 'lost-node'))
  mkdirSync(join(spare, 'recovery'), { mode: 0o700 })
  mkdirSync(join(spare, 'sandbox'), { mode: 0o700 })
  const cfg = join(spare, 'worker.json')
  const standby = read(cfg)
  standby.pollSeconds = 1
  standby.sources = [{ ref: 'documents', kind: 'files', requiredFiles: ['proof.txt'] }]
  standby.repositories = worker.repositories
  standby.targets = worker.targets
  standby.rules = [{ ...worker.rules[0], restoreOnly: true, targetRefs: ['recovery', 'sandbox'] }]
  writeFileSync(cfg, JSON.stringify(standby))
  start('worker', spare)
  await until(
    () => cli('capabilities').workers.find((w) => w.workerId === 'spare')?.grants[0]?.restoreOnly,
    'standby enrollment',
  )
  const recovery = cli('restore-preview', 'documents', latest.backup.snapshotId, 'spare', 'recovery')
  assert.equal(recovery.isolated, true)
  const job = cli('restore', recovery.id)
  assert.equal(cli('restore', recovery.id).id, job.id)
  await until(() => cli('run', job.id).state === 'succeeded', 'retained restore')
  assert.equal(cli('run', job.id).workerId, 'spare')
  const restored = join(spare, 'recovery', job.id, 'proof.txt')
  assert.equal(readFileSync(restored, 'utf8'), 'Backup Hub\n')
  writeFileSync(restored, 'operator reviewed the result')
  assert.equal(cli('restore', recovery.id).state, 'succeeded')
  assert.equal(readFileSync(restored, 'utf8'), 'operator reviewed the result')
  assert.equal(cli('policies')[0].workerId, 'worker-one')
  assert.equal(cli('incidents').length, 0)
  const measurements = cli('reliability').policies[0]
  assert.equal(typeof measurements.restoreSeconds, 'number')
  assert.equal(typeof measurements.restorePointAgeSeconds, 'number')
  assert.equal(measurements.standby, undefined)

  // Opt in only after the manual recovery. The automatic drill must use
  // a distinct disposable target even with the original worker unavailable.
  await stop(panel)
  hub.standbyChecks = [{ project: 'studio', policy: 'documents', workerId: 'spare', targetRef: 'sandbox', interval: 'P7D' }]
  writeFileSync(hubPath, JSON.stringify(hub))
  const restarted = start('hub', join(install, 'hub'))
  await until(async () => {
    assert.equal(restarted.exitCode, null)
    try { return (await request(port, ca, '/readyz')).status === 200 } catch (e) {
      if (e.code !== 'ECONNREFUSED') throw e
    }
  }, 'restarted Hub')
  const proof = await until(() => cli('reliability').policies[0].standby, 'scheduled standby drill')
  assert.equal(proof.workerId, 'spare')
  assert.equal(proof.trigger, 'standby')
  assert.equal(proof.kind, 'test')
  assert.equal(proof.targetRef, 'sandbox')
  assert.equal(proof.snapshotId, latest.backup.snapshotId)
  assert.equal(proof.state, 'succeeded')
  assert.equal(readFileSync(restored, 'utf8'), 'operator reviewed the result')
})
