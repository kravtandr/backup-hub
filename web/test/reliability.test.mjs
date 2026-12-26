import { test } from 'node:test'
import assert from 'node:assert/strict'
import { api, capacity, choices, freshness, measurement, snapshotStatus, tested } from '../src/data.ts'

test('a successful test cannot hide a missing or anomalous recovery point', () => {
  const policy = { name: 'docs', maxRecoveryPointAge: 'PT1H' }
  const when = '2026-12-26T12:00:00Z'
  for (const [extra, label] of [[{ missing: true }, 'Не найден'], [{ reviewReason: 'BACKUP_SIZE_ANOMALY' }, 'Нужна проверка']]) {
    const backup = { project: 'shop', state: 'succeeded', testedAt: when, dataAt: when, snapshotId: 'id', ...extra }
    const data = { project: 'shop', now: when, latest: { docs: { backup } } }
    assert.equal(freshness(data, policy), 'missing')
    assert.equal(tested(data, policy), false)
    assert.equal(snapshotStatus(backup), label)
    if (backup.missing) assert.deepEqual(choices(data, backup), [])
  }
})

test('unknown evidence is not a zero-second recovery or an empty disk', () => {
  assert.equal(measurement(), 'Нет данных')
  assert.equal(measurement(0), '0 с')
  assert.equal(measurement(0.3), '< 1 с')
  assert.equal(capacity({ total: 0, available: 0 }).warning, false)
  assert.equal(capacity({ total: 100, available: 10 }).warning, true)
  assert.equal(capacity({ total: 100, available: 30 }).forecast, 'Нет прогноза')
  const small = capacity({ total: 100, available: 30, daysLeft: 0 })
  assert.equal(small.warning, true)
  assert.equal(small.forecast, 'Осталось меньше суток')
})

test('scoped reliability rejects a foreign project or active run', async (t) => {
  const call = api('', () => {}, 'shop')
  const replies = [{ project: 'studio' }, { project: 'shop', running: [{ project: 'studio' }] }]
  t.mock.method(globalThis, 'fetch', async () => Response.json(replies.shift()))
  for (let i = 0; i < 2; i++) await assert.rejects(call('reliability'), { code: 'PROJECT_MISMATCH' })
})
