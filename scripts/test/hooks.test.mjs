import test from 'node:test'
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, realpathSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { resolve, join } from 'node:path'

const installer = resolve('scripts/hooks.sh')
test('hook follows the active worktree and never replaces unrelated hooks', (t) => {
  const tmp = mkdtempSync(join(realpathSync(tmpdir()), 'hook test-'))
  t.after(() => rmSync(tmp, { recursive: true, force: true }))
  const base = join(tmp, 'base'), linked = join(tmp, 'linked')
  const env = { ...process.env, GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_NOSYSTEM: '1' }
  // This test also runs from Git's own pre-commit environment.
  for (const name of execFileSync('git', ['rev-parse', '--local-env-vars'], { encoding: 'utf8' }).trim().split('\n')) delete env[name]
  delete env.MIGRATE_HOOK
  const run = (cwd, cmd, ...args) => execFileSync(cmd, args, { cwd, env, encoding: 'utf8', stdio: 'pipe' })
  const git = (...args) => run(base, 'git', ...args)
  const file = '.githooks/pre-commit'
  const hook = join(base, '.git/hooks/pre-commit')
  mkdirSync(join(base, '.githooks'), { recursive: true })
  git('init', '-q')
  writeFileSync(join(base, file), '#!/bin/sh\necho base > result\n', { mode: 0o755 })
  git('add', file)
  git('-c', 'user.name=test', '-c', 'user.email=test@example.org', 'commit', '-qm', 'fixture')
  git('worktree', 'add', '--detach', linked)
  run(base, 'bash', installer)
  run(linked, 'bash', installer)
  rmSync(hook)
  symlinkSync(join(base, file), hook)
  assert.throws(() => run(linked, 'bash', installer), /Legacy worktree link/)
  env.MIGRATE_HOOK = '1'
  run(linked, 'bash', installer)
  writeFileSync(join(linked, file), '#!/bin/sh\necho linked > result\n')
  for (const dir of [linked, base]) {
    run(dir, 'git', 'hook', 'run', 'pre-commit')
    assert.equal(readFileSync(join(dir, 'result'), 'utf8').trim(), dir === linked ? 'linked' : 'base')
  }
  writeFileSync(hook, 'custom')
  assert.throws(() => run(linked, 'bash', installer), /Existing hook left intact/)
  git('config', 'core.hooksPath', '.manager')
  assert.throws(() => run(linked, 'bash', installer), /Existing hooksPath/)
  assert.equal(readFileSync(hook, 'utf8'), 'custom')
})
