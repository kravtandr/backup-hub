// Optional external sampler. Run it beside the storage, never from Hub or a
// browser request. Only an aggregate with a bound identity crosses into Hub.
import { execFileSync } from 'node:child_process'
import { lstatSync, mkdtempSync, readFileSync, renameSync, rmSync, statfsSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'

const name = /^[a-z0-9][a-z0-9._-]{0,62}$/
function requireValid(value) {
  if (!value) throw new Error('Invalid storage reading')
}
function bytes(value) {
  requireValid(Number.isSafeInteger(value) && value >= 0)
  return value
}

// The AWS CLI handles authentication. Do not log its output or return object
// names, continuation tokens or credentials. Paginate explicitly to bound RAM.
function listPage(endpoint, region, bucket, prefix, token) {
  const args = ['s3api', 'list-objects-v2', '--endpoint-url', endpoint, '--region', region,
    '--bucket', bucket, '--prefix', prefix, '--no-paginate', '--output', 'json', '--no-cli-pager']
  if (token) args.push('--continuation-token', token)
  return JSON.parse(execFileSync('aws', args, {
    timeout: 30000, maxBuffer: 8 * 1024 * 1024, stdio: ['ignore', 'pipe', 'pipe'],
  }))
}

function currentObjects([endpoint, region, bucket, ...prefixes], list) {
  const url = new URL(endpoint)
  requireValid(url.protocol === 'https:' && !url.username && !url.password && url.pathname === '/' && !url.search && !url.hash)
  requireValid(region && name.test(region) && bucket && name.test(bucket) && prefixes.length)
  for (const prefix of prefixes) {
    requireValid(/^[a-zA-Z0-9_][a-zA-Z0-9._/-]*\/$/.test(prefix) && prefixes.filter(p => prefix.startsWith(p)).length === 1)
  }
  let usedBytes = 0
  for (const prefix of prefixes) {
    let token
    const seen = new Set()
    do {
      const page = list(endpoint, region, bucket, prefix, token)
      const objects = page.Contents ?? []
      requireValid(typeof page.IsTruncated === 'boolean' && page.KeyCount === objects.length && Array.isArray(objects))
      for (const object of objects) {
        requireValid(object.Key.startsWith(prefix))
        usedBytes = bytes(usedBytes + bytes(object.Size))
      }
      if (!page.IsTruncated) break
      token = page.NextContinuationToken
      requireValid(typeof token === 'string' && token && !seen.has(token))
      seen.add(token)
    } while (true)
  }
  return { kind: 'current-objects', usedBytes }
}

function sample(kind, args, list) {
  if (kind === 'current-objects') return currentObjects(args, list)
  if (kind === 'volume') {
    requireValid(args.length === 1)
    const { blocks, bsize, bavail } = statfsSync(args[0], { bigint: true })
    requireValid(blocks > 0n && bsize > 0n && bavail >= 0n && bavail <= blocks)
    return { kind, totalBytes: bytes(Number(blocks * bsize)), usedBytes: bytes(Number((blocks - bavail) * bsize)) }
  }
  requireValid((kind === 'usage' && args.length === 1) || (kind === 'quota' && args.length === 2))
  requireValid(args.every(n => /^\d+$/.test(n)))
  const [usedBytes, totalBytes] = args.map(n => bytes(Number(n)))
  if (kind === 'quota') requireValid(totalBytes > 0)
  return { kind, usedBytes, totalBytes }
}

export function publish([project, workerId, pool, output, kind, ...args], list = listPage) {
  requireValid([project, workerId, pool].every(value => value && name.test(value)))
  const at = new Date().toISOString()
  const reading = { project, workerId, name: pool, at, ...sample(kind, args, list) }
  // Use a dedicated private directory. Refuse to replace an unrelated file.
  const parent = dirname(output)
  const existing = lstatSync(output, { throwIfNoEntry: false })
  if (existing) {
    requireValid(existing.isFile() && !(existing.mode & 0o177) && existing.size <= 4096)
    const old = JSON.parse(readFileSync(output, 'utf8'))
    requireValid(old.project === project && old.workerId === workerId && old.name === pool && old.kind === kind && old.at <= at)
  }
  const tmp = mkdtempSync(join(parent, '.usage-'))
  try {
    const file = join(tmp, 'reading')
    writeFileSync(file, JSON.stringify(reading) + '\n', { mode: 0o600, flag: 'wx' })
    renameSync(file, output)
  } finally {
    rmSync(tmp, { recursive: true, force: true })
  }
}

if (import.meta.main) {
  try {
    publish(process.argv.slice(2))
  } catch {
    console.error('Storage sample not published. Check scope, source, permissions and destination.')
    process.exitCode = 1
  }
}
