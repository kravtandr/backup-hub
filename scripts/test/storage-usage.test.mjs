import test from 'node:test'
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { lstatSync, mkdtempSync, readFileSync, rmSync, symlinkSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { publish } from '../storage-usage.mjs'

function fixture(t) {
  const dir = mkdtempSync(join(tmpdir(), 'usage-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  const file = join(dir, 'pool.json')
  const read = () => JSON.parse(readFileSync(file, 'utf8'))
  return { dir, file, read, args: ['studio', 'writer', 'vault', file] }
}

test('external sampler writes a private physical volume reading without host paths', (t) => {
  const { dir, file, read, args } = fixture(t)
  const sample = () => execFileSync(process.execPath, ['scripts/storage-usage.mjs', ...args, 'volume', dir])
  sample()
  assert.equal(lstatSync(file).mode & 0o777, 0o600)
  const m = read()
  assert.equal(m.kind, 'volume')
  assert(m.totalBytes > 0 && m.totalBytes >= m.usedBytes)
  assert(!JSON.stringify(m).includes(dir))
  sample()
  assert.throws(() => publish(['other', ...args.slice(1), 'volume', dir]))
  const link = join(dir, 'link')
  symlinkSync(file, link)
  assert.throws(() => publish([...args.slice(0, 3), link, 'volume', dir]))
})

test('quota may be exceeded but cannot be inferred from consumption', (t) => {
  const { args, read } = fixture(t)
  for (const values of [[''], ['11', '0'], ['12', ''], ['1.2', '3'], ['-1', '2'], ['1', '9007199254740992']])
    assert.throws(() => publish([...args, 'quota', ...values]))
  publish([...args, 'quota', '11', '10'])
  assert.equal(read().usedBytes, 11)
  assert.equal(read().totalBytes, 10)
  const next = fixture(t)
  publish([...next.args, 'usage', '0'])
  assert.equal(next.read().usedBytes, 0)
  assert(!('totalBytes' in next.read()))
})

test('S3 folds all pages once, never publishes a partial count or previous versions as free capacity', (t) => {
  const { args, read } = fixture(t)
  const cmd = [...args, 'current-objects', 'https://storage.example', 'region-1', 'bucket', 'docs/', 'photos/']
  const calls = []
  const list = (_url, _region, _bucket, prefix, token) => {
    calls.push([prefix, token])
    return { KeyCount: 1, Contents: [{Key: prefix + 'private', Size: token ? 4 : 7}], IsTruncated: !token, NextContinuationToken: 'next' }
  }
  publish(cmd, list)
  assert.deepEqual(calls, [['docs/', undefined], ['docs/', 'next'], ['photos/', undefined], ['photos/', 'next']])
  const good = read()
  assert.equal(good.usedBytes, 22)
  assert(!('totalBytes' in good))
  assert(!/private|next|storage.example|bucket/.test(JSON.stringify(good)))
  for (const page of [{}, {KeyCount: 0, IsTruncated: true}, {KeyCount: 0, IsTruncated: true, NextContinuationToken: 'cycle'},
    {KeyCount: 1, IsTruncated: false, Contents: [{Key:'other/', Size: 1}]}, {KeyCount: 2, IsTruncated: false, Contents: []}])
    assert.throws(() => publish(cmd, () => page))
  assert.throws(() => publish([...cmd, 'docs/again/'], list))
  assert.throws(() => publish(cmd, () => { throw Error('offline') }))
  assert.deepEqual(read(), good)
})
