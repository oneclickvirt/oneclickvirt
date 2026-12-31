// Launched by server/dsh_session_test.go with an isolated controller and store.
import assert from 'node:assert/strict'
import { OneClickVirtService } from '../skills/dsh-service.mjs'

const [baseUrl, stateDir, username, role, guest, task, provider] = process.argv.slice(2)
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
  const dashboard = await restored.call('get_system_status')
  assert(dashboard[role === 'user' ? 'instances' : 'statistics'])
  const arg = { instance_id: Number(guest) }, taskID = Number(task)
  const instances = await restored.call('list_instances')
  assert(instances.list.some(row => row.id === arg.instance_id))
  const details = await restored.call('get_instance_detail', arg)
  assert.equal(details.password, '[redacted]')
  assert.equal(details.alias, 'demo')
  assert.equal((await restored.call('list_ports', arg)).list[0].hostPort, 22007)
  assert.equal((await restored.call('list_snapshots', arg)).total, 0)
  assert.equal((await restored.sshTarget(arg.instance_id)).port, 22007)
  await restored.call('get_metrics', arg)
  await restored.call('list_providers')
  const catalog = await restored.call('catalog', { provider_id: Number(provider), instance_type: 'container' })
  assert(Array.isArray(catalog.images))
  const tasks = await restored.call('tasks', arg)
  assert.equal(tasks.list[0].id, taskID)
  if (role !== 'user') {
    const detail = await restored.call('get_task_detail', { task_id: taskID })
    assert.equal(detail.progressLogs[0].message, 'step.getInstanceInfo')
    assert(!JSON.stringify(detail).includes('private command'))
  }
  await restored.call('instance_alias', { ...arg, alias: 'renamed' })
  assert.equal((await restored.call('get_instance_detail', arg)).alias, 'renamed')
  await restored.call('cancel_task', { task_id: taskID, confirm: true })
  assert.match((await restored.call('tasks', arg)).list[0].status, /^cancel(led|ling)$/)
  if (role === 'user') {
    const broken = catalog.images.find(row => row.name === 'dsh-missing-limits')
    assert.equal(broken.missingMinimums, true)
    const valid = catalog.images.find(row => row.name === 'dsh-debian')
    const create = (image, memory) => restored.call('create_instance', {
      provider_id: Number(provider), instance_type: 'container', image_id: image.id,
      cpu_id: catalog.configuration.cpuSpecs.find(spec => spec.cores === 1).id,
      memory_id: catalog.configuration.memorySpecs.find(spec => spec.sizeMB === memory).id,
      disk_id: catalog.configuration.diskSpecs.find(spec => spec.sizeMB === 10240).id,
      bandwidth_id: catalog.configuration.bandwidthSpecs[0].id,
    })
    await assert.rejects(create(broken, 512), { status: 400, message: /最低硬件要求/ })
    await assert.rejects(create(valid, 64), { status: 400, message: /512MB/ })
    const queued = await create(valid, 512)
    assert(queued.taskId > 0)
    await restored.call('cancel_task', { task_id: queued.taskId, confirm: true })
    const cancelled = (await restored.call('tasks')).list.find(row => row.id === queued.taskId)
    assert.match(cancelled.status, /^cancel(led|ling)$/)
  }
  assert.equal((await restored.logout()).remoteTokenRevoked, true)
} finally {
  restored.dispose()
}
