import test from 'node:test'
import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { once } from 'node:events'
import { mkdirSync, mkdtempSync, readFileSync, renameSync, rmSync, writeFileSync } from 'node:fs'
import { get } from 'node:https'
import { createServer } from 'node:net'
import { createInterface } from 'node:readline'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { setTimeout as pause } from 'node:timers/promises'

const bin = resolve('.build/backup-hub')
const host = '127.0.0.1'

async function freePort() {
  const socket = createServer()
  socket.listen(0, host)
  await once(socket, 'listening')
  const port = socket.address().port
  socket.close()
  await once(socket, 'close')
  return port
}

function request(port, ca, path) {
  return new Promise((resolve, reject) => {
    const req = get({ host, port, path, ca, agent: false, timeout: 5000 }, (res) => {
      const chunks = []
      res.on('data', (chunk) => chunks.push(chunk))
      res.on('end', () => resolve({ status: res.statusCode, body: Buffer.concat(chunks) }))
      res.on('error', reject)
    })
    req.on('timeout', () => req.destroy(new Error('HTTPS request timed out')))
    req.on('error', reject)
  })
}

async function until(read, description) {
  const deadline = Date.now() + 45000
  while (Date.now() < deadline) {
    const value = await read()
    if (value) return value
    await pause(300)
  }
  throw new Error('Timed out waiting for ' + description)
}

async function stop(child) {
  if (child.exitCode !== null || child.signalCode) return
  const stopped = once(child, 'exit')
  child.kill('SIGTERM')
  const timer = setTimeout(() => child.kill('SIGKILL'), 10000)
  try {
    await stopped
  } finally {
    clearTimeout(timer)
  }
}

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
  start('hub', join(install, 'hub'))
  const source = start('worker', primary)
  await until(async () => {
    for (const child of children) assert.equal(child.exitCode, null, 'service stopped before ready')
    try {
      return (await request(port, ca, '/healthz')).status === 200
    } catch (e) {
      if (e.code !== 'ECONNREFUSED') throw e
    }
  }, 'HTTPS')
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
  const file = 'examples/documents.json'
  const preview = cli('policy-preview', file)
  assert.equal(preview.expectedRevision, 0)
  const manifest = 'examples/backup-hub.json'
  const diff = cli('project-preview', manifest)
  assert.equal(diff.project, 'studio')
  assert.equal(diff.changed, true)
  assert.equal(cli('policies').length, 0)
  const applied = cli('project-apply', manifest, diff.expectedRevision)
  const plan = applied.changes[0].next
  assert.equal(plan.revision, 1)
  assert.equal(cli('project-apply', manifest, diff.expectedRevision).changed, false)
  assert.equal(cli('policy-apply', file, '0').revision, plan.revision)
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
  await stop(source)
  assert.equal(source.exitCode, 0)
  renameSync(join(primary, 'repo.secret'), join(spare, 'repo.secret'))
  renameSync(primary, join(root, 'lost-node'))
  mkdirSync(join(spare, 'recovery'), { mode: 0o700 })
  const cfg = join(spare, 'worker.json')
  const standby = read(cfg)
  standby.pollSeconds = 1
  standby.sources = [{ ref: 'documents', kind: 'files', requiredFiles: ['proof.txt'] }]
  standby.repositories = worker.repositories
  standby.targets = worker.targets.filter((t) => t.ref === 'recovery')
  standby.rules = [{ ...worker.rules[0], restoreOnly: true, targetRefs: ['recovery'] }]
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
})
