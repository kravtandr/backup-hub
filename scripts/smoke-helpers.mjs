import { once } from 'node:events'
import { get } from 'node:https'
import { createServer } from 'node:net'
import { setTimeout as pause } from 'node:timers/promises'

const host = '127.0.0.1'

export async function freePort() {
  const socket = createServer()
  socket.listen(0, host)
  await once(socket, 'listening')
  const port = socket.address().port
  socket.close()
  await once(socket, 'close')
  return port
}

export function request(port, ca, path) {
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

export async function until(read, description) {
  const deadline = Date.now() + 45000
  while (Date.now() < deadline) {
    const value = await read()
    if (value) return value
    await pause(300)
  }
  throw new Error('Timed out waiting for ' + description)
}

export async function stop(child) {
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
