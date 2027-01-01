import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtemp, readFile, writeFile, chmod, rm, stat } from 'node:fs/promises'
import path from 'node:path'
import os from 'node:os'
import { SessionStore } from './dsh-store.mjs'
import { OneClickVirtService, baseAddress, redact } from './dsh-service.mjs'
import { fixture, terminalSockets } from './dsh-fixture.mjs'
import { operations, validateArguments, apply, guide, renderToolOutput } from './dsh-plugin.mjs'
async function setup(t) {
  const directory = await mkdtemp(path.join(os.tmpdir(), 'ocv-dsh-test-')), backend = await fixture()
  const service = new OneClickVirtService({ stateDir: directory, environment: {} })
  t.after(async () => { await service.dispose(); await backend.close(); await rm(directory, { recursive: true, force: true }) })
  const login = (options = {}) => service.login({ baseUrl: backend.baseUrl, mode: 'password', username: 'admin', password: 'fixture-password', ...options })
  return { ...backend, directory, service, login }
}
test('password login persists a device token, survives restart and revokes only that token on logout', async t => {
  const f = await setup(t), result = await f.login()
  assert.equal(result.connected, true); assert.equal(result.persistent, true)
  assert(!JSON.stringify(result).includes('device-token'))
  const saved = await readFile(path.join(f.directory, 'session.json'), 'utf8')
  assert(saved.includes('device-token-1')); assert(!saved.includes('fixture-password')); assert(!saved.includes('test-admin-token'))
  if (process.platform !== 'win32') assert.equal((await stat(path.join(f.directory, 'session.json'))).mode & 0o777, 0o600)
  const restarted = new OneClickVirtService({ stateDir: f.directory, environment: {} }); t.after(() => restarted.dispose())
  assert.equal((await restarted.status()).user.username, 'admin')
  await restarted.logout()
  assert(!f.state.tokens.has('device-token-1')); assert(f.state.tokens.has('test-admin-token'))
  const third = new OneClickVirtService({ stateDir: f.directory, environment: {} }); t.after(() => third.dispose())
  assert.equal((await third.status()).connected, false)
  await assert.rejects(f.service.call('list_instances'), { code: 'SESSION_CHANGED' })
})
test('remembered device scopes stay within the selected role and allow self-revocation', async t => {
  for (const username of ['admin', 'user']) {
    const f = await setup(t)
    await f.login({ username })
    const { scopes } = f.state.requests.find(r => r.route === '/user/api-tokens').body
    assert(scopes.length > 0 && scopes.length <= 32 && scopes.join(',').length <= 512)
    assert(scopes.includes('GET /api/v1/user/info'))
    assert(scopes.includes('DELETE /api/v1/user/api-tokens/*'))
    assert(!scopes.some(s => ['/api/v1/user', '/api/v1/admin', '/api/v1/health'].includes(s)))
    assert(!scopes.some(s => s.includes('/admin/api-tokens')))
    if (username === 'user') assert(scopes.every(s => /^(?:[A-Z]+ )?\/api\/v1\/user\//.test(s)))
    assert(scopes.includes(`/api/v1/${username}/instances`))
    assert(scopes.includes(`GET /api/v1/${username}/tasks`))
    assert.equal((await f.service.logout()).remoteTokenRevoked, true)
  }
})
test('the plugin still accepts legacy success envelopes', async t => {
  const f = await setup(t)
  f.state.successCode = 0
  assert.equal((await f.login()).connected, true)
  assert.equal((await f.service.call('list_instances')).list[0].id, 7)
})
test('temporary outage keeps saved credentials; revoked login clears them', async t => {
  const f = await setup(t); await f.login()
  const restarted = new OneClickVirtService({ stateDir: f.directory, environment: {} }); t.after(() => restarted.dispose())
  f.state.failing = true
  assert.equal((await restarted.status()).connected, false)
  assert((await readFile(path.join(f.directory, 'session.json'), 'utf8')).includes('device-token'))
  f.state.failing = false
  assert.equal((await restarted.status()).connected, true)
  f.state.tokens.delete('device-token-1')
  await assert.rejects(restarted.call('list_instances'), { code: 'UNAUTHORIZED' })
  assert(!(await readFile(path.join(f.directory, 'session.json'), 'utf8')).includes('device-token'))
})
test('existing API token is not revoked; remember=false and explicit sign-out suppress environment fallback', async t => {
  const f = await setup(t)
  await f.login({ mode: 'token', token: 'test-user-token', remember: false })
  assert.equal(f.service.snapshot().persistent, false)
  assert(!(await readFile(path.join(f.directory, 'session.json'), 'utf8')).includes('test-user-token'))
  await f.service.logout(); assert(f.state.tokens.has('test-user-token'))
  const restart = new OneClickVirtService({ stateDir: f.directory, environment: { ONE_CLICK_VIRT_API_URL: f.baseUrl, ONE_CLICK_VIRT_API_TOKEN: 'test-admin-token' } }); t.after(() => restart.dispose())
  assert.equal((await restart.status()).connected, false)
})
test('token limit reports a usable alternative without saving password or a temporary JWT', async t => {
  const f = await setup(t)
  f.state.custom = ({ route, send }) => { if (route === '/user/api-tokens') { send(null, 500, 'token limit'); return true } }
  await assert.rejects(f.login(), { code: 'DEVICE_TOKEN_FAILED' }); assert.equal(f.service.snapshot().connected, false)
  assert.equal(await f.service.store.read(), undefined)
})
test('late login after logout cannot resurrect the session or leave its created device token', async t => {
  const f = await setup(t)
  let release, entered
  const ready = new Promise(resolve => { entered = resolve }), wait = new Promise(resolve => { release = resolve })
  f.state.custom = async ({ route, send }) => {
    if (route === '/user/api-tokens') { entered(); await wait; f.state.tokens.set('device-token-1', 'admin'); send({ id: 1, token: 'device-token-1' }); return true }
  }
  const login = assert.rejects(f.login()); await ready; await f.service.logout(); release()
  await login
  assert.equal(f.service.snapshot().connected, false)
  // An aborted HTTP response can be unknowable. If received, the service
  // revokes it; the tombstone always prevents restoring that credential.
  assert(!(await readFile(path.join(f.directory, 'session.json'), 'utf8')).includes('device-token'))
})
test('all Skill operations use role-specific contracts, filtered catalog, and safe output', async t => {
  const f = await setup(t)
  for (const role of ['admin', 'user']) {
    await f.login({ mode: 'token', token: 'test-' + role + '-token' })
    f.state.snapshotTask = null
    f.state.nextSnapshotTask = 2
    for (const name of ['list_instances', 'get_system_status', 'list_providers']) assert(await f.service.call(name))
    const detail = await f.service.call('get_instance_detail', { instance_id: 7 })
    assert.equal(detail.password, '[redacted]'); assert.equal(detail.sshKey, '[redacted]'); assert.equal(detail.nested.api_token, '[redacted]')
    const listImages = () => f.service.call('list_images', { search: 'test&more', provider_type: 'proxmox', os_type: 'centos', architecture: 'amd64' })
    if (role === 'admin') {
      const entries = await listImages()
      assert.equal(entries.list[0].bootWarning, 'requires_cgroup_v1')
      assert.equal(entries.list[0].imageImportTimeoutSeconds, 1800)
      assert.equal(entries.list[0].instanceInitTimeoutSeconds, 360)
      assert.equal(entries.list[0].guestBootTimeoutSeconds, 900)
      assert.equal(entries.list[0].status, 'inactive')
      assert(!/signed-secret|admin-only/.test(JSON.stringify(entries)))
    } else await assert.rejects(listImages, { code: 'FORBIDDEN' })
    const catalog = await f.service.call('catalog', { provider_id: 3, instance_type: 'vm' }); assert.equal(catalog.images[0].id, 9)
    assert.equal(catalog.total, 1)
    assert.equal(catalog.images[0].minMemoryMB, 512)
    assert(!JSON.stringify(catalog).includes('signed-secret'))
    const args = { provider_id: 3, instance_type: 'vm', image: 'debian-12', cpu: 2, memory: 1024, disk: 20, image_id: 9, cpu_id: 'cpu-1', memory_id: 'memory-1', disk_id: 'disk-1', bandwidth_id: 'bandwidth-1' }
    assert.equal((await f.service.call('create_instance', args)).taskId, 'create-task')
    const request = f.state.requests.at(-1)
    assert.equal(request.route, '/' + role + '/instances'); assert.equal(request.method, 'POST')
    if (role === 'user') { assert.equal(request.body.providerId, 3); assert.equal(request.body.cpuId, 'cpu-1'); assert.equal(request.body.cpu, undefined) }
    else { assert.equal(request.body.provider_id, 3); assert.equal(request.body.cpu, 2) }
    for (const name of ['start', 'stop', 'restart', 'delete']) {
      await f.service.call(name + '_instance', { instance_id: 7, confirm: true })
      const request = f.state.requests.at(-1)
      assert.equal(request.method, name === 'delete' && role === 'admin' ? 'DELETE' : 'POST')
      if (role === 'user') assert.deepEqual(request.body, { instanceId: 7, action: name })
    }
    await f.service.call('instance_alias', { instance_id: 7, alias: '' }); assert.equal(f.state.instances[0].alias, '')
    assert.equal((await f.service.call('get_metrics', { instance_id: 7 })).cpuUsage, 12)
    const tasks = await f.service.call('tasks', { instance_id: 7 }); assert.equal(tasks.list.length, 1); assert.equal(tasks.list[0].taskData, '[redacted]')
    assert.equal((await f.service.call('get_system_status')).user, undefined, 'dashboard output does not include the full user profile')
    await assert.rejects(f.service.call('create_snapshot', { instance_id: 7, name: 'before-upgrade' }), { code: 'CONFIRM_REQUIRED' })
    const snapshot = await f.service.call('create_snapshot', { instance_id: 7, name: 'before-upgrade', confirm: true })
    assert.equal(snapshot.taskId, 3)
    assert.deepEqual(f.state.requests.at(-1).body, { name: 'before-upgrade' })
    assert.equal((await f.service.call('get_instance_logs', { instance_id: 7 })).available, false)
    const consoleInfo = await f.service.console(7)
    assert.equal(consoleInfo.protocol, 'web')
    assert.equal(consoleInfo.capabilities.find(item => item.protocol === 'web').available, true)
    assert.match(consoleInfo.capabilities.find(item => item.protocol === 'web').webURL, /\/console\/web\/test-ticket\/$/)
    for (const uri of ['oneclickvirt://instances/list', 'oneclickvirt://providers/list', 'oneclickvirt://system/status', 'oneclickvirt://health/status']) assert(await f.service.call('resource', { uri }))
    if (role === 'admin') {
      assert(await f.service.call('health_check', { provider_id: 3 })); assert(await f.service.call('get_metrics', { provider_id: 3 }))
      assert(await f.service.call('resource', { uri: 'oneclickvirt://config/system' }))
    } else {
      const count = f.state.requests.length
      await assert.rejects(f.service.call('health_check', { provider_id: 3 }), { code: 'FORBIDDEN' })
      await assert.rejects(f.service.call('resource', { uri: 'oneclickvirt://config/system' }), { code: 'FORBIDDEN' })
      assert.equal(f.state.requests.length, count)
    }
    await assert.rejects(f.service.call('delete_instance', { instance_id: 7 }), { code: 'CONFIRM_REQUIRED' })
  }
})
test('headless apply registers tools without connection or credentials services', async t => {
  const f = await setup(t), registered = [], effects = []
  apply({ effect: cb => effects.push(cb()), inject: (services, cb) => { if (services[0] === 'tools') cb({ tools: { register: spec => registered.push(spec) } }) } }, { stateDir: f.directory, environment: { ONE_CLICK_VIRT_API_URL: f.baseUrl, ONE_CLICK_VIRT_API_TOKEN: 'test-user-token' } })
  t.after(() => effects.forEach(cleanup => cleanup?.()))
  assert.equal(registered.length, operations.length + 1)
  assert(registered.every(item => item.host === 'independent'), 'controller calls also run in a remote DSH session')
  assert.equal(registered.find(item => item.name === 'oneclickvirt_list_images').isConcurrencySafe(), true)
  const listed = await registered.find(item => item.name === 'oneclickvirt_list_instances').execute({})
  assert.equal(listed.list[0].id, 7)
  assert(guide().steps.some(step => step.includes('1800-second guest boot limit')))
  assert(guide().steps.some(step => step.includes('scrcpy handshake') && step.includes('Boot installed BlissOS 16.9.7')))
  assert(guide().steps.some(step => step.includes('Quick Install (erase disk, no OTA)') && step.includes('verified blank disk')))
  assert(guide().steps.some(step => step.includes('OCV_NET') && step.includes('ipconfig0')))
  assert(guide().templates.create_ubuntu_vm)
  assert.equal(registered.find(item => item.name === 'oneclickvirt_create_instance').isConcurrencySafe(), false)
})
test('tool output uses readable summaries and excludes credential fields', () => {
  const list = renderToolOutput('list_instances', { total: 1, list: [{ id: 7, alias: 'Web VM', status: 'running', cpu: 2, memory: 1024 }] })
  assert.match(list, /Instances: 1/)
  assert.match(list, /Web VM/)
  assert.doesNotMatch(list, /\{/)
  const detail = renderToolOutput('get_instance_detail', { id: 7, name: 'host', password: '[redacted]', sshKey: '[redacted]', status: 'running' })
  assert.doesNotMatch(detail, /password|sshKey|test-ticket/)
  const provider = renderToolOutput('list_providers', { list: [{ id: 3, name: 'Lab', type: 'incus', networkType: 'nat_ipv4', allowedNetworkTypes: ['nat_ipv4', 'ipv6_only'] }] })
  assert.match(provider, /ipv6_only/)
  assert.doesNotMatch(provider, /nat_ipv4 · nat_ipv4/)
  assert.match(renderToolOutput('catalog', { images: [], total: 0, configuration: { cpuSpecs: [], memorySpecs: [] } }), /none available/)
})
test('argument and address boundaries reject unexpected URLs, fields and destructive ambiguity', () => {
  assert.equal(baseAddress('https://example.com/api/v1/'), 'https://example.com')
  for (const url of ['file:///etc/passwd', 'https://user:secret@example.com', 'https://example.com?token=secret', 'http://example.com']) assert.throws(() => baseAddress(url))
  assert.equal(baseAddress('http://192.0.2.1', true), 'http://192.0.2.1')
  const schema = operations.find(item => item.name === 'delete_instance').parameters
  for (const args of [{ instance_id: 0, confirm: true }, { instance_id: 7 }, { instance_id: 7, confirm: false }, { instance_id: 7, confirm: true, url: 'http://example.com' }]) assert.throws(() => validateArguments(schema, args))
  assert.deepEqual(redact({ ssh_key: 'private', text: 'prefix abc"def suffix' }, ['abc"def']), { ssh_key: '[redacted]', text: 'prefix [redacted] suffix' })
})
test('fallback store migrates once to official credentials, keeps CAS and recovers a dead process lock', async t => {
  const f = await setup(t); await f.login()
  const record = await f.service.store.read(); let stored
  const provider = { readRecord: async () => stored, modifyRecord: async (_key, mutate) => { const next = await mutate(stored); if (next !== undefined) stored = next; return stored } }
  await f.service.store.attach(provider); assert.equal(stored.payload.token, record.payload.token)
  assert(!(await readFile(path.join(f.directory, 'session.json'), 'utf8')).includes('device-token'))
  await f.service.logout(); assert.equal(stored.payload.signedOut, true)
  // Reattaching must not replace an official logout with an old file login.
  await writeFile(path.join(f.directory, 'session.json'), JSON.stringify(record), { mode: 0o600 })
  await f.service.store.attach(provider); assert.equal(stored.payload.signedOut, true)
  const standalone = new SessionStore(f.directory)
  await writeFile(path.join(f.directory, 'session.lock'), JSON.stringify({ pid: 2147483647 }))
  await standalone.modify(() => ({ kind: 'grant', payload: { signedOut: true } }))
  if (process.platform !== 'win32') { await chmod(f.directory, 0o755); await assert.rejects(standalone.read(), /private/); await chmod(f.directory, 0o700) }
})
test('concurrent fallback modifications preserve compare-and-swap', async t => {
  const f = await setup(t), a = new SessionStore(f.directory), b = new SessionStore(f.directory)
  await a.modify(() => ({ counter: 0 }))
  await Promise.all(Array.from({ length: 20 }, (_, i) => (i % 2 ? a : b).modify(async value => ({ counter: value.counter + 1 }))))
  assert.equal((await a.read()).counter, 20)
})
test('polling during logout cannot rehydrate the record before its tombstone is written', async t => {
  const f = await setup(t); await f.login()
  const original = f.service.store.modify.bind(f.service.store)
  let release, entered
  const ready = new Promise(resolve => { entered = resolve }), wait = new Promise(resolve => { release = resolve })
  f.service.store.modify = async mutate => { entered(); await wait; return original(mutate) }
  const signingOut = f.service.logout(); await ready
  assert.equal((await f.service.status()).connected, false)
  await assert.rejects(f.service.call('list_instances'), { code: 'LOGIN_REQUIRED' })
  release(); await signingOut
  assert.equal((await f.service.status()).connected, false)
})

test('a delegated administrator uses the filtered provider catalog without querying global images', async t => {
  const f = await setup(t)
  f.state.tokens.set('test-delegated-token', 'normal_admin')
  await f.login({ mode: 'token', token: 'test-delegated-token' })
  await assert.rejects(() => f.service.call('list_images'), { code: 'FORBIDDEN' })
  assert(!f.state.requests.some(r => r.route === '/admin/system-images'))
  const result = await f.service.call('catalog', { provider_id: 3, instance_type: 'container' })
  assert.equal(result.images[1].providerType, 'incus')
  assert.equal(result.images[1].bootWarning, 'requires_cgroup_v1')
  assert.equal(result.images[0].bootWarning, undefined)
  const vms = await f.service.call('catalog', { provider_id: 3, instance_type: 'vm' })
  assert(!vms.images.some(image => image.bootWarning))
})
test('catalog search and paging use the selected node catalog and omit inactive choices', async t => {
  const f = await setup(t)
  await f.login({ mode: 'token', token: 'test-user-token' })
  const filtered = await f.service.call('catalog', { provider_id: 3, instance_type: 'container', search: 'centos' })
  assert.equal(filtered.total, 1)
  assert.equal(filtered.images[0].name, 'centos-7-cloud')
  assert.equal(filtered.images[0].bootWarning, 'requires_cgroup_v1')
  const page = await f.service.call('catalog', { provider_id: 3, instance_type: 'container', page: 1, pageSize: 1 })
  assert.equal(page.total, 2)
  assert.equal(page.images.length, 1)
  f.state.custom = ({ route, send }) => {
    if (route.endsWith('/instances/7/console')) {
      send({ protocol: 'native', capabilities: [{ protocol: 'native', available: true }] })
      return true
    }
  }
  const consoleInfo = await f.service.console(7)
  assert.equal(consoleInfo.capabilities[0].protocol, 'native')
})

test('DSH Remote creates a standby SSH workspace without returning credentials or switching context', async t => {
  const f = await setup(t), calls = [], state = { currentId: 'existing-machine', machines: [] }
  await f.login({ mode: 'token', token: 'test-user-token' })
  f.service.setRemoteApi({
    apiVersion: 1,
    listMachines: async () => ({ machines: state.machines, currentId: state.currentId }),
    upsertMachine: async patch => {
      calls.push({ method: 'upsertMachine', patch })
      state.machines.push({ id: patch.id, host: patch.host, username: patch.username, port: patch.port, name: patch.name, hostKeyMode: patch.hostKeyMode, passwordSet: true, credentialBackend: 'keychain' })
      return { machine: state.machines.at(-1), warnings: [] }
    },
    removeMachine: async id => { calls.push({ method: 'removeMachine', id }); state.machines = state.machines.filter(item => item.id !== id); return {} },
    pickRemoteWorkspace: async options => { calls.push({ method: 'pickRemoteWorkspace', options }); return { machineId: options.machineId, remotePath: options.remotePath, title: 'Web VM · root', workspace: { id: 'workspace-7', title: 'Web VM · root' } } },
  })
  assert.equal((await f.service.status()).remoteWorkspaceAvailable, true)
  const result = await f.service.prepareRemoteWorkspace(7, '/root/workspace', undefined, true)
  const saved = calls.find(call => call.method === 'upsertMachine').patch
  assert.equal(saved.host, '203.0.113.7'); assert.equal(saved.port, 22007); assert.equal(saved.username, 'ocv')
  assert.equal(saved.hostKeyMode, 'verify'); assert.equal(saved.password, 'guest-password'); assert.equal(saved.encryptPassword, true)
  assert.equal(calls.find(call => call.method === 'pickRemoteWorkspace').options.machineId, saved.id)
  assert.equal(calls.find(call => call.method === 'pickRemoteWorkspace').options.remotePath, '/root/workspace')
  assert.equal(result.workspace.id, 'workspace-7'); assert.equal(result.workspaceRegistered, true)
  assert.equal(result.currentMachineChanged, false); assert.equal(result.currentChatChanged, false)
  assert.equal(state.currentId, 'existing-machine')
  assert(!JSON.stringify(result).includes('guest-password'))
  assert(!JSON.stringify(result).includes('test-user-token'))
})

test('DSH Remote refuses plaintext credential storage and cleans up only a newly-created machine', async t => {
  const f = await setup(t), removed = []
  await f.login({ mode: 'token', token: 'test-user-token' })
  f.service.setRemoteApi({ apiVersion: 1, listMachines: async () => ({ machines: [] }), upsertMachine: async patch => ({ machine: { id: patch.id, passwordSet: true, credentialBackend: 'plain' }, warnings: ['secret-store-failed'] }), removeMachine: async id => removed.push(id), pickRemoteWorkspace: async () => assert.fail('must not try SSH after secure-store failure') })
  await assert.rejects(f.service.prepareRemoteWorkspace(7, '/root', undefined, true), error => error.code === 'REMOTE_CREDENTIAL_STORE_FAILED' && !error.message.includes('guest-password'))
  assert.equal(removed.length, 1)
})

test('DSH Remote validates running state, absolute paths, API availability and secure existing credentials', async t => {
  const f = await setup(t)
  await f.login({ mode: 'token', token: 'test-user-token' })
  await assert.rejects(f.service.prepareRemoteWorkspace(7, '/root'), { code: 'REMOTE_UNAVAILABLE' })
  f.service.setRemoteApi({ apiVersion: 1, listMachines: async () => ({ machines: [] }), upsertMachine: async patch => ({ machine: { id: patch.id, passwordSet: true, credentialBackend: 'keychain' }, warnings: [] }), removeMachine: async () => {}, pickRemoteWorkspace: async () => ({ title: 'ok' }) })
  await assert.rejects(f.service.prepareRemoteWorkspace(7, 'relative/path'), { code: 'INVALID_ARGUMENTS' })
  f.state.detail = { id: 7, name: 'offline', status: 'stopped', username: 'root', publicIP: '203.0.113.7', password: 'guest-password' }
  await assert.rejects(f.service.prepareRemoteWorkspace(7, '/root'), { code: 'INSTANCE_NOT_RUNNING' })
  f.state.detail = { id: 7, name: 'no-ip', status: 'running', username: 'root', password: 'guest-password' }
  await assert.rejects(f.service.prepareRemoteWorkspace(7, '/root'), { code: 'SSH_ADDRESS_MISSING' })
  f.state.detail = null
  const unencrypted = { id: 'ocv-existing', credentialBackend: 'plain', passwordSet: true }
  let upserted = false
  f.service.setRemoteApi({ apiVersion: 1, listMachines: async () => ({ machines: [unencrypted] }), upsertMachine: async () => { upserted = true }, removeMachine: async () => {}, pickRemoteWorkspace: async () => assert.fail('must keep insecure entry untouched') })
  // The fixture's controller URL is stable within this test, so derive its managed machine id from the same rule.
  const { createHash } = await import('node:crypto')
  unencrypted.id = 'ocv-' + createHash('sha256').update(f.baseUrl + '/2').digest('hex').slice(0, 10) + '-7'
  await assert.rejects(f.service.prepareRemoteWorkspace(7, '/root'), { code: 'REMOTE_CREDENTIALS_INSECURE' })
  assert.equal(upserted, false)
})

test('DSH Remote errors are scrubbed and tool arguments require explicit confirmation', async t => {
  const f = await setup(t)
  await f.login({ mode: 'token', token: 'test-user-token' })
  f.service.setRemoteApi({ apiVersion: 1, listMachines: async () => ({ machines: [] }), upsertMachine: async patch => ({ machine: { id: patch.id, passwordSet: true, credentialBackend: 'keychain' }, warnings: [] }), removeMachine: async () => {}, pickRemoteWorkspace: async () => { throw new Error('authentication failed: guest-password') } })
  await assert.rejects(f.service.prepareRemoteWorkspace(7, '/root'), error => error.code === 'REMOTE_WORKSPACE_FAILED' && !error.message.includes('guest-password'))
  const operation = operations.find(item => item.name === 'prepare_remote_workspace')
  assert.equal(operation.safe, false)
  assert.throws(() => validateArguments(operation.parameters, { instance_id: 7, remote_path: '/root' }))
  assert.doesNotThrow(() => validateArguments(operation.parameters, { instance_id: 7, remote_path: '/root', confirm: true }))
  const output = renderToolOutput('prepare_remote_workspace', { instanceId: 7, title: 'Web VM', remotePath: '/root', workspaceRegistered: true, currentMachineChanged: false, currentChatChanged: false })
  assert.match(output, /open it from the DSH workspace list/i)
  assert.match(output, /current chat session.*not changed/i)
})

test('native SSH binds one-use trust to the account, directory, target and presented keys', async t => {
  const f = await setup(t), service = f.service
  await f.login({ mode: 'token', token: 'test-user-token' })
  let prompts = 0, closed = 0, located = 0, registered = 0, trusted = false, fingerprint = 'SHA256:first'
  service.execAdapter = {
    async register(target) {
      assert(!('password' in target))
      registered++
      return async () => { closed++ }
    },
    async connect(id, signal, confirm) {
      if (!trusted) {
        prompts++
        if (!await confirm({ hostname: '203.0.113.7', port: 22007, keys: [{ type: 'ssh-ed25519', fingerprint }] })) {
          throw Object.assign(new Error('unknown'), { code: 'EXEC_HOST_SSH_HOST_KEY_UNTRUSTED' })
        }
      }
      return { sandbox: { enforcement: 'full' } }
    },
  }
  service.nativeWorkspace = {
    async locate(handle, path) { located++; return { path: path === '/bad' ? '' : path } },
    async register(path, title) { return { id: 'workspace', title } },
  }
  const args = { instance_id: 7, remote_path: '/work', mode: 'native', confirm: true }
  const chat = () => service.call('prepare_remote_workspace', args)
  const panel = (challenge, path = '/work') => service.prepareNativeWorkspace(7, path, undefined, { challenge })
  await assert.rejects(chat(), { code: 'REMOTE_HOSTKEY' })
  const initial = await panel()
  const schema = operations.find(item => item.name === 'prepare_remote_workspace').parameters
  assert.throws(() => validateArguments(schema, { ...args, challenge: initial.challenge }), { code: 'INVALID_ARGUMENTS' })
  const wrongDirectory = await panel(initial.challenge, '/changed')
  assert.notEqual(initial.challenge, wrongDirectory.challenge)
  const replay = await panel(initial.challenge)
  fingerprint = 'SHA256:changed'
  const changed = await panel(replay.challenge)
  assert.equal(changed.keys[0].fingerprint, fingerprint)
  service.trustChallenges.get(7).expires = Date.now() - 1
  const expired = await panel(changed.challenge)
  assert(expired.challenge)
  assert.equal(located, 0)
  assert.equal(registered, closed)
  const workspace = await panel(expired.challenge)
  assert.equal(workspace.enforcement, 'full')
  assert.equal(workspace.currentChatChanged, false)
  assert.equal(workspace.workspaceRegistered, true)
  assert.doesNotMatch(JSON.stringify(workspace), /guest-password|test-user-token|challenge/)
  assert.equal(registered - closed, 1)
  assert((await panel(expired.challenge)).challenge, 'consumed challenge cannot be reused')
  trusted = true
  await assert.rejects(panel(undefined, '/bad'), { code: 'REMOTE_NOT_A_DIRECTORY' })
  assert.equal((await chat()).workspace.id, workspace.workspace.id)
  assert.equal(registered - closed, 1, 'failure did not disconnect an existing host')
  assert.equal(prompts, 8)
  await service.logout()
  assert.equal(closed, registered)
  assert.equal(service.trustChallenges.size, 0)
  assert.deepEqual((await service.status()).execHostInstances, [])
})

test('native failure cleans up its own host, leaves no password and never tries a different transport', async t => {
  const f = await setup(t)
  await f.login({ mode: 'token', token: 'test-user-token' })
  let closed = 0, remote = 0
  f.service.execAdapter = {
    register: async () => async () => { closed++ },
    async connect() { throw new Error('Permission denied: guest-password') },
  }
  f.service.nativeWorkspace = {}
  f.service.setRemoteApi({ apiVersion: 1, listMachines() { remote++ }, upsertMachine() {}, removeMachine() {}, pickRemoteWorkspace() {} })
  const args = { instance_id: 7, remote_path: '/home/ocv', confirm: true }
  await assert.rejects(f.service.call('prepare_remote_workspace', args), e => e.code === 'REMOTE_AUTH' && !e.message.includes('guest-password'))
  await assert.rejects(f.service.call('prepare_remote_workspace', { ...args, mode: 'native', use_password: true }), { code: 'INVALID_ARGUMENTS' })
  assert.equal(closed, 1)
  assert.equal(remote, 0)
})

test('DSH Remote rejects a shared NAT address collision and a password save without strict host verification', async t => {
  const f = await setup(t)
  await f.login({ mode: 'token', token: 'test-user-token' })
  let saved = 0, removed = 0, picked = 0
  const machines = [{ id: 'other', host: '203.0.113.7', port: 22008, username: 'ocv' }]
  f.service.setRemoteApi({
    apiVersion: 1, listMachines: async () => ({ machines }),
    upsertMachine: async patch => { saved++; return { machine: { id: patch.id, credentialBackend: 'secret', passwordSet: true, hostKeyMode: 'off' } } },
    removeMachine: async () => { removed++ }, pickRemoteWorkspace: async () => { picked++ },
  })
  const prepare = () => f.service.prepareRemoteWorkspace(7, '/home/ocv', undefined, true)
  await assert.rejects(prepare(), { code: 'REMOTE_TARGET_CHANGED' })
  assert.equal(saved, 0)
  machines.length = 0
  await assert.rejects(prepare(), { code: 'REMOTE_HOSTKEY' })
  assert.equal(saved, 1)
  assert.equal(removed, 1)
  assert.equal(picked, 0)
})

test('terminal sessions are panel-only, role scoped and tied to the current Linux instance', async t => {
  const sockets = terminalSockets(t)
  assert(!operations.some(item => item.name === 'enable_exec' || item.name.startsWith('terminal_')))
  for (const username of ['user', 'admin']) {
    const f = await setup(t)
    await f.login({ username })
    const args = { instance_id: 7, protocol: 'ssh' }
    const result = await f.service.openTerminal(args)
    const socket = sockets.at(-1)
    assert.deepEqual(Object.keys(result), ['terminal'])
    assert.equal(socket.url.href, f.baseUrl.replace('http:', 'ws:') + '/api/v1/' + username + '/instances/7/ssh')
    assert.equal(socket.options.headers.Authorization, 'Bearer device-token-1')
    const run = (action, fields, signal) => f.service.terminal({ ...result, instance_id: 7, action: 'terminal_' + action, ...fields }, signal)
    await assert.rejects(run('input', { instance_id: 8, data: 'x' }), { code: 'TERMINAL_CLOSED' })
    await assert.rejects(run('resize', { cols: -1, rows: 10 }), { code: 'INVALID_ARGUMENTS' })
    await assert.rejects(run('input', { data: 'x'.repeat(65537) }), { code: 'INVALID_ARGUMENTS' })
    await run('resize', { cols: 80, rows: 25 })
    await run('input', { data: '{"type":"ping"}' })
    assert.deepEqual(socket.sent, [JSON.stringify({ type: 'resize', cols: 80, rows: 25 }), Buffer.from('{"type":"ping"}')])
    const read = run('read')
    await assert.rejects(run('read'), { code: 'TERMINAL_BUSY' })
    socket.onmessage({ data: Buffer.from('中文✓') })
    socket.onmessage({ data: new Uint8Array([0, 255]).buffer })
    assert.deepEqual(Buffer.from((await read).data, 'base64'), Buffer.concat([Buffer.from('中文✓'), Buffer.from([0, 255])]))
    const stop = new AbortController(), pending = run('read', {}, stop.signal)
    stop.abort()
    await assert.rejects(pending, { name: 'AbortError' })
    socket.onmessage({ data: 'bye' })
    socket.onclose()
    assert.deepEqual(await run('read'), { data: Buffer.from('bye').toString('base64'), closed: true })
    assert.equal(f.service.terminals.size, 0)
    await assert.rejects(run('read'), { code: 'TERMINAL_CLOSED' })
    const next = await f.service.openTerminal(args)
    assert.notEqual(next.terminal, result.terminal)
    const pendingRead = assert.rejects(run('read', next), { code: 'TERMINAL_CLOSED' })
    await f.service.logout()
    await pendingRead
    assert(sockets.at(-1).closed)
    assert.equal(f.service.terminals.size, 0)
  }
})

test('terminal creation rejects arbitrary targets, unavailable protocols and non-Linux guests', async t => {
  const f = await setup(t), sockets = terminalSockets(t)
  await f.login()
  const open = protocol => f.service.openTerminal({ instance_id: 7, protocol, url: 'wss://ignored.invalid' })
  f.state.detail = { id: 7, username: 'guest', osType: 'windows', status: 'running' }
  await assert.rejects(open('ssh'), { code: 'TERMINAL_UNAVAILABLE' })
  f.state.detail = { ...f.state.detail, osType: 'debian12', isFrozen: true }
  await assert.rejects(open('ssh'), { code: 'INSTANCE_NOT_RUNNING' })
  f.state.detail = { ...f.state.detail, isFrozen: false, username: '' }
  f.state.custom = ({ route, send }) => {
    if (route.endsWith('/console')) {
      send({ capabilities: [
        { protocol: 'serial', available: true, terminal: true },
        { protocol: 'attach', available: false, terminal: true },
        { protocol: 'exec', available: true, terminal: false },
      ] })
      return true
    }
  }
  for (const protocol of ['ssh', 'web', '../ssh', 'serial&user=1', 'attach', 'exec']) await assert.rejects(open(protocol), { code: 'TERMINAL_UNAVAILABLE' })
  assert.equal(sockets.length, 0)
  await open('serial')
  assert.equal(sockets[0].url.href, f.baseUrl.replace('http:', 'ws:') + '/api/v1/admin/instances/7/console/terminal/ws?protocol=serial')
  sockets[0].onmessage({ data: Buffer.alloc(2 * 1024 * 1024 + 1) })
  assert(sockets[0].closed)
  for (let i = 0; i < 4; i++) await open('serial')
  await assert.rejects(open('serial'), { code: 'TERMINAL_LIMIT' })
  await f.service.call('delete_instance', { instance_id: 7, confirm: true })
  assert(sockets.every(socket => socket.closed))
})

test('a cancelled terminal handshake immediately releases the session slot', async t => {
  const f = await setup(t), sockets = terminalSockets(t, { autoOpen: false })
  await f.login()
  const controller = new AbortController()
  const pending = f.service.openTerminal({ instance_id: 7, protocol: 'ssh' }, controller.signal)
  const until = Date.now() + 3000
  while (!sockets.length && Date.now() < until) await new Promise(resolve => setTimeout(resolve, 5))
  controller.abort()
  await assert.rejects(pending, { code: 'TERMINAL_CONNECT' })
  assert.equal(f.service.terminals.size, 0)
  assert(sockets[0].closed)
})

test('active consoles recheck controller access and close after revocation or an instance lock', async t => {
  const sockets = terminalSockets(t)
  for (const changed of ['lock', 'revoke', 'logout']) {
    const f = await setup(t)
    await f.login()
    const args = { instance_id: 7, protocol: 'ssh' }
    const { terminal } = await f.service.openTerminal(args)
    const socket = sockets.at(-1)
    f.service.terminals.get(terminal).checked = 0
    if (changed === 'lock') f.state.detail = { id: 7, osType: 'linux', status: 'running', isFrozen: true }
    if (changed === 'revoke') f.state.tokens.delete('device-token-1')
    if (changed === 'logout') await f.service.store.modify(() => ({ kind: 'grant', payload: { signedOut: true } }))
    await assert.rejects(f.service.terminal({ terminal, instance_id: 7, action: 'terminal_input', data: 'x' }),
      { code: { lock: 'TERMINAL_CLOSED', revoke: 'UNAUTHORIZED', logout: 'SESSION_CHANGED' }[changed] })
    assert(socket.closed)
    assert.deepEqual(socket.sent, [])
    assert.equal(f.service.terminals.size, 0)
  }
})

test('only a confirmed Linux panel action can enable the bundled DSH host service', async t => {
  const f = await setup(t), changes = [], effects = []
  let post
  apply({
    effect: fn => effects.push(fn()),
    get: name => name === 'pluginManager' ? {
      setBundleEnabled: (...args) => { changes.push(args); return { application: 'applied', diagnostic: 'private' } },
    } : undefined,
    inject(names, fn) {
      if (names[0] === 'connection') fn({ connection: { fetch: { register: route => { post = route.fetch } } } })
    },
  }, { stateDir: f.directory, environment: { ONE_CLICK_VIRT_API_URL: f.baseUrl, ONE_CLICK_VIRT_API_TOKEN: 'test-user-token' } })
  t.after(async () => { for (const fn of effects.reverse()) await fn?.() })
  const submit = (data, type = 'application/json') => post(new Request('http://dsh.local/api/oneclickvirt.plugin', {
    method: 'POST', body: JSON.stringify({ action: 'enable_exec', instance_id: 7, ...data }), headers: { 'Content-Type': type },
  }))
  assert.equal((await submit({ confirm: true }, 'text/plain')).status, 415)
  assert.equal((await (await submit({})).json()).error.code, 'CONFIRM_REQUIRED')
  f.state.detail = { id: 7, osType: 'ios' }
  assert.equal((await (await submit({ confirm: true })).json()).error.code, 'TERMINAL_UNAVAILABLE')
  assert.deepEqual(changes, [])
  f.state.detail = { id: 7, osType: 'unknown', image: 'lab/ubuntu24.04' }
  assert.deepEqual(await (await submit({ confirm: true, name: 'other', enabled: false })).json(), { data: { outcome: 'applied' } })
  assert.deepEqual(changes, [['@deepseek-ai/dsh-client-ui-exec-host', true]])
})
