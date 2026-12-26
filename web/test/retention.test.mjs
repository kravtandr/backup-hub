import { test } from 'node:test'
import assert from 'node:assert/strict'
import { projectFiles } from '../src/data.ts'
import { calendar, profileOf, profiles, selection } from '../src/retention.ts'

test('retention presets roundtrip without treating arbitrary aliases as GFS', () => {
  for (const [name, profile] of Object.entries(profiles)) assert.equal(profileOf(profile.value), name)
  assert.equal(profileOf({ last: 1, daily: 2 }), 'custom')
  assert.equal(profileOf({ daily: 7, weekly: 4, monthly: 12, yearly: 0 }), 'gfs')
  assert.equal(calendar(profiles.gfs.value, { daily: 5, weekly: 1 }), 'Дни: 5/7 · Недели: 1/4 · Месяцы: 0/12')
  assert.equal(selection(['weekly', 'monthly']), 'неделя · месяц')
  assert.match(selection([]), /сохранён/)
})

test('export keeps GFS and replica bindings but not worker IDs, passwords or operational fields', () => {
  const project = 'shop'
  const primary = { project, name: 'shop-primary', retention: { daily: 7, secret: 'ignored' } }
  const replicas = Array.from({ length: 128 }, (_, i) => ({
    project, name: `copy-${i}`, replicaOf: primary.name, originRepositoryId: 'pinned',
    workerId: 'ignored', retention: { last: 1, secret: 'ignored' },
  }))
  const files = projectFiles({ project, policies: [...replicas, primary] }).map((s) => JSON.parse(s))
  assert.deepEqual(files[0].policies[0], { name: primary.name, retention: { daily: 7 } })
  assert.deepEqual(files[1].policies, [{ name: 'copy-127', replicaOf: primary.name, retention: { last: 1 } }])
})
