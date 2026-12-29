import { test } from 'node:test'
import assert from 'node:assert/strict'
import { api, checkSummary } from '../src/data.ts'
import { totals, fillLevel } from '../src/storage.ts'

test('summary is a directory request, never inherits or changes the active project', async (t) => {
  const requests = []
  t.mock.method(globalThis, 'fetch', async (path, opts) => {
    requests.push([path, opts.headers['X-Backup-Project']])
    return Response.json(path === '/v1/summary' ? [] : { project: 'shop' })
  })
  const shop = api('', () => {}, 'shop')
  await api('', () => {}, '')('summary')
  await shop('summary')
  await shop('status')
  assert.deepEqual(requests, [['/v1/summary', undefined], ['/v1/summary', undefined], ['/v1/status', 'shop']])
  for (const names of [['shop', 'shop'], ['studio'], ['shop', 'other'], ['studio', 'shop', 'other']]) {
    assert.throws(() => checkSummary(['shop', 'studio'], names.map((project) => ({ project }))), { code: 'PROJECT_MISMATCH' })
  }
})

test('directory counts jobs and workers but never adds up bytes from potentially shared storage', () => {
  const storage = [{ usage: { usedBytes: 60, totalBytes: 100, availableBytes: 40 } }]
  const rows = checkSummary(['east', 'west'], [
    { project: 'west', policies: 3, fresh: 1, offline: 1, workers: 2, openIncidents: 4, storage },
    { project: 'east', policies: 2, fresh: 2, offline: 0, workers: 1, openIncidents: 1, storage },
  ])
  assert.deepEqual(totals(rows), { projects: 2, policies: 5, fresh: 3, workers: 3, online: 2, incidents: 5 })
  assert.equal(totals([{ ...rows[0], workers: undefined }]).online, undefined)
})

test('a missing quota is not a full disk and zero usage is not a missing value', () => {
  for (const usage of [{usedBytes: 0}, {usedBytes: 1, totalBytes: 0}, {usedBytes: 1, totalBytes: 100}]) {
    assert.equal(fillLevel(usage), undefined)
  }
  const level = (usedBytes, extra) => fillLevel({ usedBytes, totalBytes: 1000, availableBytes: Math.max(1000-usedBytes, 0), ...extra })
  assert.equal(level(0).label, '0%')
  assert.equal(level(1).label, '<1%')
  assert.equal(level(899).urgent, false)
  assert.equal(level(900).warning, 'Мало места')
  assert.equal(level(999).label, '>99%')
  assert.equal(level(1000).free, '0 Б')
  assert.equal(level(1001).percent, 100)
  assert.equal(level(1001).warning, 'Нет места')
  assert.equal(level(600, { daysLeft: 0 }).forecast, 'Меньше суток')
  assert.equal(level(600, { daysLeft: 7 }).urgent, false)
  assert.equal(level(600, { daysLeft: 6 }).urgent, true)
  const stale = level(999, { daysLeft: 1, stale: true })
  assert.equal(stale.forecast, undefined)
  assert.equal(stale.warning, undefined)
  assert.equal(stale.urgent, false)
})
