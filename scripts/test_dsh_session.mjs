// Launched by server/dsh_session_test.go with an isolated controller and store.
import assert from 'node:assert/strict'
import { OneClickVirtService } from '../skills/dsh-service.mjs'

const [baseUrl, stateDir, username, role] = process.argv.slice(2)
assert.equal(new URL(baseUrl).hostname, '127.0.0.1')
const open = () => new OneClickVirtService({ stateDir, environment: {} })
const first = open()
try {
  const login = await first.login({ baseUrl, mode: 'password', username, password: process.env.DSH_TEST_PASSWORD, remember: true })
  assert.equal(login.persistent, true)
} finally {
  first.dispose()
}
const restored = open()
try {
  const status = await restored.status()
  assert.equal(status.connected, true)
  assert.equal(status.user.userType, role)
  await restored.call('get_system_status')
  assert.equal((await restored.logout()).remoteTokenRevoked, true)
} finally {
  restored.dispose()
}
