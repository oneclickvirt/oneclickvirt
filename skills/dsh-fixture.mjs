// Isolated HTTP fixture. No hypervisor, production endpoint or real token.
import http from 'node:http'
import { once } from 'node:events'
export async function fixture() {
  const state = { requests: [], tokens: new Map([['test-admin-token', 'admin'], ['test-user-token', 'user']]), nextToken: 0, nextSnapshotTask: 2, snapshotTask: null, instances: [{ id: 7, name: 'host-original', alias: 'Web VM', status: 'running', cpu: 2, memory: 1024, providerName: 'Lab', canStart: true, canStop: true, canRestart: true, canDelete: true }], detail: null, successCode: 200, failing: false, custom: null }
  const task = { id: 2, taskType: 'create', instanceId: 7, instanceName: 'host-original', canCancel: true, progress: 60, status: 'running', remainingTime: 184, statusMessage: 'step.installerStarted', taskData: '{"password":"hidden"}', progressLogs: JSON.stringify([{ t: '12:00:00', p: 10, m: 'Preparing disk', command: 'private command', output: 'private output' }, { t: '12:00:09', p: 60, m: 'step.installerStarted' }]) }
  const server = http.createServer(async (req, res) => {
    try {
      const input = []; for await (const data of req) input.push(data)
      const body = input.length ? JSON.parse(Buffer.concat(input)) : undefined
      const url = new URL(req.url, 'http://localhost'), route = url.pathname.replace('/api/v1', ''), token = req.headers.authorization?.replace('Bearer ', '')
      state.requests.push({ route, method: req.method, query: Object.fromEntries(url.searchParams), body, token })
      const send = (data, status = 200, msg = '') => { res.writeHead(status, { 'Content-Type': 'application/json' }); res.end(JSON.stringify({ code: status < 400 ? state.successCode : status, data, msg })) }
      if (state.custom && await state.custom({ req, res, route, token, body, send })) return
      if (state.failing) return send(null, 503, 'temporary outage')
      if (route === '/auth/captcha') return send({ captchaId: 'captcha-1', picPath: 'data:image/png;base64,aW1hZ2U=' })
      if (route === '/auth/login') return body.password === 'fixture-password' ? send({ token: body.username === 'admin' ? 'test-admin-token' : 'test-user-token' }) : send(null, 401, 'bad password')
      const role = state.tokens.get(token)
      if (!role) return send(null, 401, 'revoked')
      if (route.startsWith('/admin/') && role !== 'admin') return send(null, 403, 'admin only')
      if (route === '/user/info') return send({ user: { id: role === 'admin' ? 1 : 2, username: role, userType: role } })
      if (route === '/user/api-tokens' && req.method === 'POST') { const id = ++state.nextToken, value = 'device-token-' + id; state.tokens.set(value, role); return send({ id, token: value }) }
      if (/^\/user\/api-tokens\/\d+$/.test(route) && req.method === 'DELETE') { state.tokens.delete('device-token-' + route.split('/').at(-1)); return send({}) }
      if (/^\/(admin|user)\/instances$/.test(route) && req.method === 'GET') return send({ list: state.instances.filter(row => !url.searchParams.get('name') || row.name.includes(url.searchParams.get('name'))), total: state.instances.length })
      if (/^\/(admin|user)\/instances$/.test(route) && req.method === 'POST') return send({ taskId: 'create-task', status: 'pending' })
      if (/^\/(admin|user)\/instances\/7$/.test(route) && req.method === 'GET') return send(state.detail || { ...state.instances[0], publicIP: '203.0.113.7', networkType: 'nat_ipv4', hasSshMapping: true, sshPort: 22007, disk: 20480, username: 'ocv', osType: 'debian', password: 'guest-password', sshKey: 'private-key', nested: { api_token: 'secret' } })
      if (/^\/(admin|user)\/instances\/7\/console$/.test(route) && req.method === 'GET') return send({ protocol: 'web', protocols: ['web', 'vnc'], capabilities: [{ protocol: 'web', available: true, repairable: false, webURL: '/api/v1/' + route.split('/')[1] + '/instances/7/console/web/test-ticket/', webExpiresAt: '2026-12-31T12:00:00Z' }, { protocol: 'vnc', available: true, repairable: false }] })
      if (/^\/(admin|user)\/instances\/7\/alias$/.test(route)) { state.instances[0].alias = body.alias; return send({ alias: body.alias }) }
      if (/^\/admin\/instances\/7$/.test(route) && req.method === 'DELETE') return send({ taskId: 'delete-task' })
      if (/^\/admin\/instances\/7\/action$/.test(route) || route === '/user/instances/action') return send({ taskId: 'power-task' })
      if (route === '/admin/providers' || route === '/user/providers/available') return send({ list: [{ id: 3, name: 'Lab', type: 'incus', status: 'active', architecture: 'amd64', ...(role === 'admin' ? { container_enabled: true, vm_enabled: true, nodeMemoryTotal: 16384, nodeDiskTotal: 102400, availableCpuCores: 6, availableMemory: 12288, currentContainerCount: 2 } : { containerEnabled: true, vmEnabled: true }), sshPassword: 'provider-password' }, { id: 4, name: 'Mobile', type: 'docker', architecture: 'arm64', status: 'active', allowedNetworkTypes: ['nat_ipv4'], ...(role === 'admin' ? { container_enabled: true, vm_enabled: false } : { containerEnabled: true, vmEnabled: false }) }], total: 2 })
      if (route === '/user/instance-type-permissions') return send({ canCreateContainer: true, canCreateVM: true })
      if (route.endsWith('/capabilities')) return send({ supportedTypes: route.includes('/4/') ? ['container'] : ['container', 'vm'], guestProfiles: [] })
      if (route === '/admin/system-images' && req.method === 'GET') {
        if (url.searchParams.get('search') !== 'test&more' || url.searchParams.get('providerType') !== 'proxmox' || url.searchParams.get('osType') !== 'centos' || url.searchParams.get('architecture') !== 'amd64') return send(null, 400)
        return send({ total: 1, list: [{ id: 10, name: 'centos-20170504', status: 'inactive', imageImportTimeoutSeconds: 1800, instanceInitTimeoutSeconds: 360, guestBootTimeoutSeconds: 900, bootWarning: 'requires_cgroup_v1', url: 'signed-secret', description: 'admin-only' }] })
      }
      if (route === '/user/images/filtered') {
        const type = url.searchParams.get('instance_type')
        if (url.searchParams.get('provider_id') === '4') {
          return send(type === 'container' ? [{ id: 11, name: 'idroid-arm64', displayName: 'iDroid ARM64', architecture: 'arm64', osType: 'ios', instanceType: type, minMemoryMB: 8192, minDiskMB: 40960 }, { id: 12, name: 'idroid-v0.7.1', architecture: 'arm64', osType: 'ios', instanceType: type, minMemoryMB: 8192, minDiskMB: 40960, bootWarning: 'idroid_display_unavailable' }] : [])
        }
        if (url.searchParams.get('provider_id') !== '3' || !['container', 'vm'].includes(type)) return send(null, 400)
        const images = [{ id: 9, name: 'debian-12', architecture: 'amd64', instanceType: type, imageUrl: 'signed-secret', minMemoryMB: 512 }]
        if (type === 'container') images.push({ id: 10, name: 'centos-7-cloud', providerType: 'incus', architecture: 'amd64', instanceType: type, instanceInitTimeoutSeconds: 360, guestBootTimeoutSeconds: 0, bootWarning: 'requires_cgroup_v1' })
        return send(images)
      }
      if (route === '/user/instance-config') return send({
        cpuSpecs: [{ id: 'cpu-1', cores: 1, name: '1 CPU' }],
        memorySpecs: [{ id: 'memory-1', sizeMB: 4096, name: '4 GB' }, { id: 'memory-8gb', sizeMB: 8192, name: '8 GB' }],
        diskSpecs: [{ id: 'disk-1', sizeMB: 20480, name: '20 GB' }, { id: 'disk-40gb', sizeMB: 40960, name: '40 GB' }],
        bandwidthSpecs: [{ id: 'bandwidth-1', name: '1 Mbps' }],
      })
      if (route.endsWith('/dashboard')) return send(role === 'admin' ? {
        statistics: { totalUsers: 10, totalProviders: 2, totalInstances: 1, runningInstances: 1, totalContainers: 0, totalVMs: 1, activeProviders: 2, activeUsers: 8 },
        resourceUsage: { totalCpuCores: 8, usedCpuCores: 2, totalMemoryMB: 16384, usedMemoryMB: 1024, totalDiskMB: 102400, usedDiskMB: 20480 },
        systemStatus: { cpuUsage: 12.56, memoryUsage: 25, diskUsage: 17, uptime: '23m58.160018834s' },
        recentInstances: state.instances, recentUsers: [{ id: 2, username: 'user', createdAt: '2026-12-30T12:00:00Z' }],
      } : {
        user: { id: 2, username: 'user' }, usedQuota: 1, totalQuota: 3,
        instances: { total: 1, running: 1, stopped: 0, containers: 0, vms: 1 }, recentInstances: state.instances,
        resourceUsage: { cpu: 2, maxCpu: 4, memory: 1024, maxMemory: 8192, disk: 20480, maxDisk: 51200, maxSnapshots: 3, usedSnapshots: 1, remainingSnapshots: 2 },
      })
      if (route === '/admin/instances/7/port-mappings') return send([{ id: 1, instanceId: 7, hostPort: 22007, guestPort: 22, protocol: 'tcp', isSsh: true, status: 'active' }])
      if (route === '/user/instances/7/ports') return send({ list: [{ id: 1, hostPort: 22007, guestPort: 22, protocol: 'tcp', isSSH: true, status: 'active' }], publicIP: '203.0.113.7', total: 1 })
      if (route.endsWith('/instances/7/snapshots') && req.method === 'POST') { state.snapshotTask = { id: ++state.nextSnapshotTask, status: 'pending', taskType: 'snapshot_create', instanceId: 7, instanceName: 'host-original', canCancel: true, progress: 0 }; return send({ task: state.snapshotTask }) }
      if (route.endsWith('/instances/7/snapshots') && req.method === 'GET') return send({ list: [{ id: 12, name: 'baseline', status: 'ready', sizeBytes: 1073741824, createdAt: '2026-12-26T11:30:00Z' }, ...(state.snapshotTask ? [{ id: 13, name: 'before-upgrade', status: 'ready', sizeBytes: 2147483648, createdAt: '2026-12-31T12:00:00Z' }] : [])], total: state.snapshotTask ? 2 : 1 })
      if (route === '/admin/tasks/2') return send(task)
      if (route === '/admin/tasks/3' && state.snapshotTask) return send(state.snapshotTask)
      if (route.endsWith('/tasks/2/cancel') && req.method === 'POST') { task.canCancel = false; task.status = 'cancelling'; return send(null) }
      if (route.endsWith('/tasks')) {
        const list = [{ id: 1, instanceId: 99, taskType: 'restart', status: 'failed', errorMessage: 'unrelated' }, ...(state.snapshotTask ? [state.snapshotTask] : []), { ...task, ...(role === 'admin' ? { progressLogs: undefined } : {}) }]
          .filter(row => !url.searchParams.get('status') || row.status === url.searchParams.get('status'))
        return send({ list, total: list.length })
      }
      if (route.endsWith('/health-check') || route.endsWith('/monitoring/resources') || route === '/health' || route === '/config') return send({ healthy: true, cpuUsage: 12, nested: { token: 'hidden', value: 2 } })
      send(null, 404, 'unimplemented fixture route ' + route)
    } catch { if (!res.headersSent) res.writeHead(500); res.end('{}') }
  })
  server.listen(0, '127.0.0.1'); await once(server, 'listening')
  return { state, baseUrl: 'http://127.0.0.1:' + server.address().port, close: async () => { server.closeAllConnections(); await new Promise(resolve => server.close(resolve)) } }
}

// Keep real DSH bridge requests and xterm rendering in the UI test. Only the
// controller's WebSocket peer is replaced.
export function terminalSockets(t, { autoOpen = true } = {}) {
  const sockets = []
  t.mock.method(globalThis, 'WebSocket', function (url, options) {
    const socket = {
      url, options, bufferedAmount: 0, sent: [],
      send(data) { this.sent.push(data) },
      close() { this.closed = true; this.onclose() },
    }
    sockets.push(socket)
    if (autoOpen) queueMicrotask(() => socket.onopen())
    return socket
  })
  return sockets
}
