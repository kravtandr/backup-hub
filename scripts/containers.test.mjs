import test from 'node:test'
import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { freePort, request, stop, until } from './smoke-helpers.mjs'

const driver = process.env.BH_TEST_DRIVER ?? 'compose'
assert(['compose', 'k3s'].includes(driver))

test(driver + ' keeps encrypted backups and restores across replacements', async (t) => {
  // The test owns its image tag, project, kubeconfig and data. Never use a user's cluster.
  const root = mkdtempSync(resolve('.build/containers-'))
  const name = 'bh-' + randomBytes(6).toString('hex')
  const dir = join(root, 'private')
  const image = 'backup-hub:' + name
  const env = { ...process.env, BH_DIR: dir, BH_IMAGE: image, KUBECONFIG: join(root, 'kubeconfig') }
  delete env.BH_USER
  delete env.BH_PORT
  const port = await freePort()
  const call = (bin, ...args) =>
    execFileSync(bin, args, { encoding: 'utf8', env, timeout: 600000, stdio: 'pipe' })
  const compose = (...args) =>
    call('docker', 'compose', '-f', 'compose.yaml', '-p', name, '--env-file', join(dir, 'compose.env'), ...args)
  const context = 'k3d-' + name
  const kubeArgs = ['--context', context, '--namespace', name]
  const kube = (...args) => call('kubectl', ...kubeArgs, ...args)
  const config = join(dir, 'install/agent/client.json')
  const cli = (...args) => JSON.parse(call('.build/backup-hub', 'ctl', '--config', config, ...args))
  let cleanup, forward
  let built = false
  t.after(async () => {
    if (forward) await stop(forward)
    cleanup?.()
    if (built) call('docker', 'image', 'rm', image)
    rmSync(root, { recursive: true, force: true })
  })

  call('docker', 'build', '--quiet', '--tag', image, '.')
  built = true
  const init = () => call('bash', 'deploy/init.sh', driver, String(port))
  init()
  assert.throws(init, 'cannot overwrite an existing installation')
  const ca = readFileSync(join(dir, 'install/agent/ca.pem'))
  const checkPanel = async () => {
    if (driver === 'k3s') {
      forward = spawn('kubectl', [...kubeArgs, 'port-forward', '--address', '127.0.0.1',
        'service/backup-hub', port + ':8443'], { env, stdio: ['ignore', 'ignore', 'inherit'] })
    }
    await until(async () => {
      try {
        return (await request(port, ca, '/healthz')).status === 200
      } catch (e) {
        if (e.code !== 'ECONNREFUSED' && e.code !== 'ECONNRESET') throw e
      }
    }, 'verified HTTPS')
    assert.equal((await request(port, ca, '/v1/status')).status, 401)
    assert.match((await request(port, ca, '/')).body.toString(), /squirrel\.png/)
    assert.deepEqual(cli('projects').projects, ['studio'])
    await until(() => cli('capabilities').workers[0]?.grants.length, 'worker enrollment')
  }

  let execHub, execWorker, replace
  if (driver === 'compose') {
    compose('--profile', 'tools', 'config', '--quiet')
    cleanup = () => compose('down')
    const up = () => compose('up', '-d', '--force-recreate', '--wait', '--wait-timeout', '90')
    up()
    assert.equal(compose('port', 'backup-hub', '8443').trim(), '127.0.0.1:' + port)
    const agent = compose('run', '--rm', '--no-deps', '-T', 'agent', 'ctl', '--config', '/agent/service.json', 'projects')
    assert.deepEqual(JSON.parse(agent).projects, ['studio'])
    execHub = (...args) => compose('exec', '-T', 'backup-hub', ...args)
    execWorker = (...args) => compose('exec', '-T', 'worker', ...args)
    replace = up
  } else {
    const apiPort = await freePort()
    call('k3d', 'cluster', 'create', name, '--no-lb', '--api-port', '127.0.0.1:' + apiPort,
      '--kubeconfig-update-default=false', '--kubeconfig-switch-context=false',
      '--image', 'rancher/k3s:v1.36.8-k3s1@sha256:be6b5f16c4979560eb7a6450470bff646e84e7c1f00d6cfc473c6c0894b2a834',
      '--timeout', '240s', '--wait',
      '--k3s-arg', '--disable=traefik,servicelb,metrics-server@server:0',
      '--k3s-arg', '--snapshotter=native@server:0')
    cleanup = () => call('k3d', 'cluster', 'delete', name)
    writeFileSync(env.KUBECONFIG, call('k3d', 'kubeconfig', 'get', name), { mode: 0o600 })
    assert.equal(call('kubectl', 'config', 'current-context').trim(), context)
    kube('wait', '--for=condition=Ready', 'node', '--all', '--timeout=180s')
    const server = context + '-server-0'
    call('bash', '-o', 'pipefail', '-c',
      'docker image save "$1" | docker exec -i "$2" ctr images import --no-unpack -', 'load', image, server)
    call('docker', 'exec', server, 'ctr', 'images', 'tag', 'docker.io/library/' + image, 'docker.io/library/backup-hub:local')
    call('bash', 'deploy/k3s/install.sh', context, name)
    assert.throws(() => call('bash', 'deploy/k3s/install.sh', context, name), /AlreadyExists/)
    assert.equal(kube('get', 'service/backup-hub', '-o', 'jsonpath={.spec.type}'), 'ClusterIP')
    execHub = (...args) => kube('exec', 'deployment/backup-hub', '--', ...args)
    execWorker = (...args) => kube('exec', 'deployment/backup-worker', '--', ...args)
    replace = async () => {
      await stop(forward)
      kube('rollout', 'restart', 'deployment/backup-hub', 'deployment/backup-worker')
      for (const role of ['hub', 'worker']) kube('rollout', 'status', 'deployment/backup-' + role, '--timeout=180s')
    }
  }

  await checkPanel()
  for (const exec of [execHub, execWorker]) {
    exec('sh', '-ec', 'test "$(id -u)" != 0 && test ! -e /var/run/secrets/kubernetes.io/serviceaccount/token')
    assert.throws(() => exec('touch', '/config/write-test'), /Read-only file system/)
  }
  execHub('sh', '-ec', 'test ! -e /vault && test ! -e /config/repo.secret && test ! -e /config/worker.json')
  execWorker('sh', '-ec', 'test -s /config/repo.secret && test ! -e /config/hub.json')
  assert.throws(() => execWorker('touch', '/source/write-test'), /Read-only file system/)
  const manifest = 'examples/backup-hub.json'
  const preview = cli('project-preview', manifest)
  assert.equal(preview.changed, true)
  assert.equal(cli('project-apply', manifest, preview.expectedRevision).changed, true)
  await until(() => cli('policies')[0].ackRevision === 1, 'policy acknowledgment')
  const first = cli('backup', 'documents', 'first-backup')
  const latest = await until(() => {
    const data = cli('status').latest.documents
    return data.test && data
  }, 'backup and test restore')
  assert.equal(latest.backup.id, first.id)
  assert.equal(latest.test.state, 'succeeded')
  assert.equal(latest.test.snapshotId, latest.backup.snapshotId)
  const db = execWorker('stat', '-c', '%i', '/state/worker.db')

  await replace()
  await checkPanel()
  assert.equal(execWorker('stat', '-c', '%i', '/state/worker.db'), db)
  assert.equal(cli('backup', 'documents', 'first-backup').id, first.id)
  const point = cli('snapshots', 'documents')[0]
  assert.equal(point.snapshotId, latest.backup.snapshotId)
  const plan = cli('restore-preview', 'documents', point.snapshotId, 'worker-one', 'recovery')
  assert.equal(plan.isolated, true)
  const job = cli('restore', plan.id)
  await until(() => cli('run', job.id).state === 'succeeded', 'retained restore after replacement')
  assert.equal(execWorker('cat', '/state/recovery/' + job.id + '/proof.txt'), 'Backup Hub\n')
  assert.equal(cli('incidents').length, 0)
})
