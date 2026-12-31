import assert from 'node:assert/strict'
import path from 'node:path'
import os from 'node:os'
import { mkdtemp, rm } from 'node:fs/promises'
import { createRequire } from 'node:module'
import { pathToFileURL } from 'node:url'
import * as Plugin from '../skills/dsh-plugin.mjs'
import { SESSION_RECORD } from '../skills/dsh-store.mjs'
import { fixture } from '../skills/dsh-fixture.mjs'
const runtime = process.argv[2]
if (!runtime) throw new Error('Pass an isolated official DSH runtime directory containing node_modules')
const require = createRequire(path.join(path.resolve(runtime), 'package.json'))
const load = name => import(pathToFileURL(require.resolve(name)))
const available = name => {
  try { require.resolve(name); return true } catch (error) {
    if (error.code !== 'MODULE_NOT_FOUND') throw error
    return false
  }
}
const registry = available('@deepseek-ai/dsh-tool-registry-native') ? '@deepseek-ai/dsh-tool-registry-native' : '@deepseek-ai/dsh-tool-executor-native'
const [{ Context }, prompt, tools, native, { evaluatePluginCompatibility }] = await Promise.all([
  '@deepseek-ai/cordis', '@deepseek-ai/dsh-system-prompt', '@deepseek-ai/dsh-tools', registry, '@deepseek-ai/dsh-app-boot',
].map(load))
const manifest = createRequire(import.meta.url)('../package.json')
assert.equal(evaluatePluginCompatibility(manifest), undefined)
assert.equal(evaluatePluginCompatibility(manifest, {}, '1.0.0-rc.1'), undefined)
const credentials = await load('@deepseek-ai/dsh-credentials-local')
const directory = await mkdtemp(path.join(os.tmpdir(), 'ocv-official-dsh-')), backend = await fixture()
let ctx
const boot = async () => {
  ctx = new Context()
  if (available('@deepseek-ai/dsh-session-data-persisted')) await ctx.plugin((await load('@deepseek-ai/dsh-session-data-persisted')).default)
  if (registry === '@deepseek-ai/dsh-tool-registry-native') await ctx.plugin((await load('@deepseek-ai/dsh-session-projection')).default)
  await ctx.plugin(prompt.default)
  await ctx.plugin(tools.default)
  await ctx.plugin(native)
  await ctx.plugin(credentials.default, { dshHome: directory, watch: false })
  await ctx.plugin(Plugin, { stateDir: path.join(directory, 'fallback'), environment: {} })
}
const execute = async (name, args = {}) => {
  const result = await ctx.tools.execute({ calls: [{ type: 'tool-call', id: 'ocv-check', name: 'oneclickvirt_' + name, arguments: JSON.stringify(args) }], signal: new AbortController().signal })
  return result.results[0].result
}
try {
  await boot()
  const schemas = typeof ctx.tools.schemas === 'function' ? ctx.tools.schemas() : ctx.tools.getAll()
  assert.equal(schemas.length, Plugin.operations.length + 1)
  for (const key of ['prepare_remote_workspace', 'list_ports', 'list_snapshots', 'cancel_task', 'get_task_detail', 'register_exec_host']) {
    assert(Plugin.operations.some(op => op.name === key), key)
  }
  assert.equal((await execute('guide')).isError, false)
  assert.equal((await execute('list_instances')).isError, true)
  assert.equal(ctx.get('connection'), undefined)
  await ctx.credentials.modifyRecord(SESSION_RECORD, () => ({ kind: 'grant', payload: { id: 'official-device', baseUrl: backend.baseUrl, token: 'test-user-token', persistent: true } }))
  const listed = await execute('list_instances'); assert.equal(listed.isError, false); assert.equal(listed.value.list[0].id, 7)
  assert.equal((await execute('list_images')).isError, true)
  assert.equal((await execute('list_ports', { instance_id: 7 })).value.list[0].hostPort, 22007)
  assert.equal((await execute('list_snapshots', { instance_id: 7 })).value.list[0].name, 'baseline')
  const snapshot = await execute('create_snapshot', { instance_id: 7, name: 'dsh-host-test', confirm: true })
  assert.equal(snapshot.isError, false, JSON.stringify(snapshot))
  assert.equal(snapshot.value.instanceId, 7)
  assert.equal(snapshot.value.taskId, 3)
  assert.equal(snapshot.value.status, 'pending')
  assert.equal((await execute('cancel_task', { task_id: 2, confirm: false })).isError, true)
  assert.equal((await execute('prepare_remote_workspace', { instance_id: 7, remote_path: '/tmp', confirm: false })).isError, true)
  assert.equal((await execute('register_exec_host', { instance_id: 7, confirm: false })).isError, true)
  assert.equal((await execute('get_task_detail', { task_id: 2 })).isError, true)
  assert.equal((await execute('cancel_task', { task_id: 2, confirm: true })).value.taskId, 2)
  assert.equal((await execute('health_check', { provider_id: 3 })).isError, true)
  assert.equal((await execute('delete_instance', { instance_id: 7, confirm: false })).isError, true)
  await ctx.fiber.dispose(); await boot()
  const restored = await execute('get_instance_detail', { instance_id: 7 }); assert.equal(restored.isError, false); assert.equal(restored.value.password, '[redacted]')
  console.log(JSON.stringify({ runtime: require('@deepseek-ai/dsh-tools/package.json').version, nativeTools: schemas.length, noWebRequired: true, officialCredentialsRestart: true, result: 'passed' }))
} finally { await ctx?.fiber.dispose(); await backend.close(); await rm(directory, { recursive: true, force: true }) }
