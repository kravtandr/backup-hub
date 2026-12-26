// Build a persistent, private learning environment using the real CLI.
// Only a newly created installation is populated. Never open existing data.
import { execFileSync } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = dirname(dirname(fileURLToPath(import.meta.url)))
const path = resolve(process.argv[2] ?? join(root, '.runtime', 'studio'))
const port = process.argv[3] ?? '8443'
process.umask(0o077)
mkdirSync(dirname(path), { recursive: true })
execFileSync(join(root, '.build', 'backup-hub'), ['init', '--dir', path, '--port', port], {
  stdio: 'inherit',
})
const worker = join(path, 'worker')
for (const name of ['files', 'repo', 'recovery', 'sandbox']) mkdirSync(join(worker, name))
const key = join(worker, 'repo.secret')
writeFileSync(key, randomBytes(32).toString('hex') + '\n', { flag: 'wx' })
writeFileSync(join(worker, 'files', 'proof.txt'), 'Backup Hub\n', { flag: 'wx' })
const init = execFileSync(join(root, '.tools', 'bin', 'restic'), ['init', '--json'], {
  cwd: worker,
  encoding: 'utf8',
  env: { HOME: worker, RESTIC_REPOSITORY: join(worker, 'repo'), RESTIC_PASSWORD_FILE: key },
})
const { id } = JSON.parse(init)
if (!/^[a-f0-9]{64}$/.test(id)) throw Error('Unexpected repository identity')
const config = join(worker, 'worker.json')
const data = JSON.parse(readFileSync(config, 'utf8'))
data.pollSeconds = 2
data.sources = [{ ref: 'documents', kind: 'files', path: 'files', requiredFiles: ['proof.txt'] }]
data.repositories = [
  { ref: 'vault', id, location: 'repo', passwordFile: 'repo.secret', protection: 'standard' },
]
data.targets = [
  { ref: 'sandbox', purpose: 'test', root: 'sandbox' },
  { ref: 'recovery', purpose: 'recovery', root: 'recovery' },
]
data.rules = [
  {
    sourceRef: 'documents',
    repositoryRef: 'vault',
    targetRefs: ['sandbox', 'recovery'],
    retentionRef: 'keep-30d',
    minInterval: 'PT15M',
    minTestInterval: 'PT1H',
    maxBytes: 104857600,
  },
]
writeFileSync(config, JSON.stringify(data, null, 2) + '\n')
console.log('Local example created. Start Hub and worker separately. This data is all on one disk.')
