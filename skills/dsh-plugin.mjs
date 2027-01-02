import { realpathSync } from 'node:fs'
import { mkdtemp, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { createRequire } from 'node:module'
import { pathToFileURL } from 'node:url'
import { sshRegistry } from './dsh-exec.mjs'
import { OneClickVirtService, VirtError, isLinuxGuest } from './dsh-service.mjs'

const id = { type: 'integer', minimum: 1 }
const page = { page: id, pageSize: { type: 'integer', minimum: 1, maximum: 100 } }
const instance = { instance_id: id }
const confirm = { type: 'boolean', const: true }
const spec = (name, description, properties = {}, required = [], safe = true) => ({ name, description, parameters: { type: 'object', properties, required, additionalProperties: false }, safe })
export const operations = [
  spec('list_instances', 'List instances accessible to the signed-in account. Search uses the original host name, not the display alias.', { ...page, name: { type: 'string' }, status: { type: 'string' } }),
  spec('create_instance', 'Create a VM or container only when requested by the user. Read list_providers and catalog first. Administrators use image/cpu/memory/disk; users use catalog image_id and the four specification IDs. Check tasks before retrying. For installerStarted, verify the desktop in Web Console. Read the initial Dockurr Windows login only in the panel.', { provider_id: id, instance_type: { type: 'string', enum: ['container', 'vm'] }, image: { type: 'string' }, cpu: id, memory: id, disk: id, bandwidth: id, user_id: id, name: { type: 'string' }, description: { type: 'string' }, network_type: { type: 'string', enum: ['nat_ipv4', 'nat_ipv4_ipv6', 'dedicated_ipv4', 'dedicated_ipv4_ipv6', 'ipv6_only', 'no_port_mapping'] }, image_id: id, cpu_id: { type: 'string' }, memory_id: { type: 'string' }, disk_id: { type: 'string' }, bandwidth_id: { type: 'string' } }, ['provider_id', 'instance_type'], false),
  ...['start', 'stop', 'restart'].map(action => spec(action + '_instance', action + ' the explicitly selected instance. The API queues work; inspect tasks and reread instance state.', instance, ['instance_id'], false)),
  spec('delete_instance', 'Permanently delete the exact user-requested instance. Confirm the identity and user intent before setting confirm=true. Never delete an instance merely to troubleshoot it.', { ...instance, confirm: { type: 'boolean', const: true } }, ['instance_id', 'confirm'], false),
  spec('get_instance_detail', 'Read instance details. Passwords, private keys and platform credentials are redacted.', instance, ['instance_id']),
  spec('list_ports', 'List the selected instance port mappings and protocols.', instance, ['instance_id']),
  spec('list_snapshots', 'List existing snapshots of one instance.', { ...instance, ...page }, ['instance_id']),
  spec('create_snapshot', 'Create a named snapshot only when the user confirms the instance and snapshot name. Check the returned task before retrying.', { ...instance, name: { type: 'string', maxLength: 128 }, confirm }, ['instance_id', 'name', 'confirm'], false),
  spec('get_task_detail', 'Read administrator task details and recent progress steps. Users can read progress with tasks.', { task_id: id }, ['task_id']),
  spec('cancel_task', 'Request cancellation for one cancellable task only after the user confirms the task ID. Check tasks afterwards.', { task_id: id, confirm }, ['task_id', 'confirm'], false),
  spec('register_exec_host', 'After explicit confirmation, register this running SSH instance as a native DSH execution host for the current login. Uses OpenSSH keys or agent only. The user must select and verify the host in DSH. No automatic switch, connection or command.', { ...instance, confirm }, ['instance_id', 'confirm'], false),
  spec('unregister_exec_host', 'After confirmation, disconnect and unregister an execution host created by this plugin. Leaves the instance intact.', { ...instance, confirm }, ['instance_id', 'confirm'], false),
  spec('prepare_remote_workspace', 'Only after explicit user confirmation, verify an existing directory over SSH and prepare a remote workspace. Native DSH uses local SSH keys or agent and can install its runtime on the instance. For an unknown host the person must verify the fingerprint in the OneClickVirt instance panel. Optional dsh-remote may manage SSH configuration and store an instance password only with separate explicit consent. Never switch chats, pass a password or approve host keys from chat.', { ...instance, remote_path: { type: 'string', maxLength: 1024 }, mode: { type: 'string', enum: ['native', 'remote'] }, use_password: { type: 'boolean' }, confirm }, ['instance_id', 'remote_path', 'confirm'], false),
  spec('list_images', 'Read the global image catalog as a super administrator, including inactive entries and confirmed boot warnings. Use catalog for node-specific choices.', { ...page, search: { type: 'string' }, os_type: { type: 'string' }, architecture: { type: 'string' }, provider_type: { type: 'string' }, instance_type: { type: 'string', enum: ['container', 'vm'] } }),
  spec('list_providers', 'List provider nodes visible to this account. Ordinary users receive only their available providers.', page),
  spec('health_check', 'Run an administrator-authorized health check on a provider node.', { provider_id: id }, ['provider_id'], false),
  spec('get_instance_logs', 'Read diagnostic instance state and task errors. The current HTTP API does not expose guest logs; available=false explicitly reports that limit.', { ...instance, lines: id }, ['instance_id']),
  spec('get_system_status', 'Read dashboard status and resource totals for the current account.'),
  spec('get_metrics', 'Read system, provider or instance monitoring. Ordinary users can read their own instances; provider metrics require an administrator.', { ...instance, provider_id: id, hours: { type: 'integer', minimum: 1, maximum: 168 } }),
  spec('instance_alias', 'Update the selected instance display alias; empty clears it. The original host name and search behavior stay unchanged.', { ...instance, alias: { type: 'string', maxLength: 128 } }, ['instance_id', 'alias'], false),
  spec('catalog', 'Read node-specific images and specification IDs. Filter by search or use page and pageSize for large lists. For bootWarning=requires_cgroup_v1 use a compatible node or another image. For idroid_display_unavailable prefer iDroid v0.8 or newer. Apply warnings only to the returned archive, provider and architecture.', { provider_id: id, instance_type: { type: 'string', enum: ['container', 'vm'] }, search: { type: 'string', maxLength: 128 }, ...page }, ['provider_id']),
  spec('tasks', 'Read task status, progress and errors. An accepted task is not proof that VM creation or a power action completed.', { ...page, ...instance, status: { type: 'string' } }),
  spec('resource', 'Read a resource from the OneClickVirt Skill. Configuration is administrator-only and credentials are redacted.', { uri: { type: 'string', enum: ['oneclickvirt://instances/list', 'oneclickvirt://providers/list', 'oneclickvirt://system/status', 'oneclickvirt://health/status', 'oneclickvirt://config/system'] } }, ['uri']),
]

export const guide = () => ({
  login: 'Sign in from the OneClickVirt sidebar page. Passwords and tokens never belong in chat or tool arguments. CLI/CI can use ONE_CLICK_VIRT_API_URL and ONE_CLICK_VIRT_API_TOKEN.',
  steps: ['Read list_providers, then catalog for the selected provider and instance type.', 'For Android, iOS (iDroid) and macOS, select a returned image by name or ID. Check minMemoryMB and minDiskMB. ReDroid 16.0.0 requires ashmemCompat and defaults to a 1800-second guest boot limit. Other ReDroid tags default to 180 seconds. Select ReDroid 15 on incompatible nodes. Android Emulator needs KVM, 8 vCPUs, 12 GiB of RAM and 16 GiB of disk. Open supported web consoles from the panel and keep session tickets private. For iDroid, allow startup to finish past the boot logo. Verify input in Settings and return with Home Swipe.', 'Use list_ports and list_snapshots for an instance. Check canCancel in tasks before requesting cancellation. For native execution use register_exec_host only on explicit request. Select the execution host in DSH and check its connection before working there. Unregister it when finished.', 'Use prepare_remote_workspace on request with an instance ID and an existing absolute directory. Prefer native DSH Execution Host with SSH keys or agent. Verify unknown SSH keys only in the instance panel. The optional dsh-remote extension can manage SSH config and save a password in secure storage with consent. Open the resulting workspace in DSH to start a new chat. The current chat stays on its original host. Check sandbox enforcement before assuming restricted command support.', 'For the bundled ReDroid viewer, wait for the scrcpy handshake and valid display dimensions. Then verify touch in Settings. Use Quick Install (erase disk, no OTA) only on a verified blank disk. It erases the target after two confirmations. If a Proxmox BlissOS 16.9.7 FOSS disk has no EFI loader, try Boot installed BlissOS 16.9.7 on the prepared DVD when available. Keep the disk intact.', 'For the Android-x86 9.0-r2 VESA installer on managed Proxmox IPv4 NAT, leave the OCV_NET CD attached through first boot. Verify eth0 against ipconfig0 before port forwarding.', 'Create with explicit resource choices from that catalog. Administrators use numeric resources; ordinary users use specification IDs.', 'Read tasks and instance details after accepted mutations. Never repeat an interrupted create/delete without checking server state.', 'Use the same explicit instance ID for power actions, metrics and display aliases. Only delete when the user has asked to remove that exact instance.'],
  templates: {
    create_debian_container: { provider_id: '<from list_providers>', instance_type: 'container', image: '<Debian image from catalog>', cpu: 2, memory: 1024, disk: 20 },
    create_ubuntu_vm: { provider_id: '<from list_providers>', instance_type: 'vm', image: '<Ubuntu image from catalog>', cpu: 2, memory: 2048, disk: 20 },
    troubleshoot_instance: ['get_instance_detail', 'get_metrics', 'tasks', 'health_check (administrator)'],
    quick_status_check: ['get_system_status', 'list_instances', 'list_providers', 'resource: oneclickvirt://health/status'],
  },
})

export function validateArguments(schema, args) {
  if (!args || typeof args !== 'object' || Array.isArray(args) || Object.keys(args).some(key => !Object.hasOwn(schema.properties, key))) throw new VirtError('INVALID_ARGUMENTS', 'Invalid tool arguments')
  for (const key of schema.required) if (!Object.hasOwn(args, key)) throw new VirtError('INVALID_ARGUMENTS', 'Missing ' + key)
  for (const [key, value] of Object.entries(args)) {
    const item = schema.properties[key]
    if ((item.type === 'integer' && (!Number.isSafeInteger(value) || value < (item.minimum || 0) || value > (item.maximum || Number.MAX_SAFE_INTEGER))) || (item.type === 'string' && (typeof value !== 'string' || (item.maxLength && Array.from(value).length > item.maxLength))) || (item.type === 'boolean' && typeof value !== 'boolean') || (item.enum && !item.enum.includes(value)) || (Object.hasOwn(item, 'const') && item.const !== value)) throw new VirtError('INVALID_ARGUMENTS', 'Invalid ' + key)
  }
}

const items = value => Array.isArray(value) ? value : Array.isArray(value?.list) ? value.list : []
const textValue = value => value === true ? 'yes' : value === false ? 'no' : String(value ?? '—').replace(/[\r\n\t]+/g, ' ').slice(0, 500)
const label = key => key.replace(/([a-z])([A-Z])/g, '$1 $2').replaceAll('_', ' ').toLowerCase()
  .replace(/\b(cpu|mb|gb|ip|ssh|vm|id|os)\b/g, word => word.toUpperCase())
const summary = (value, depth = 0) => {
  const lines = []
  for (const [key, item] of Object.entries(value || {})) {
    if (item == null || item === '' || item === '[redacted]' || /(?:token|password|key|cookie|secret|credential|command|output|webURL|taskData|progressLogs)/i.test(key)) continue
    if (typeof item === 'object') {
      if (depth < 2 && !Array.isArray(item)) lines.push(...summary(item, depth + 1).map(line => label(key) + ' · ' + line))
      continue
    }
    if (typeof item === 'string' && /^[\[{]/.test(item.trim())) continue
    lines.push(label(key) + ': ' + textValue(item))
    if (lines.length >= 40) break
  }
  return lines
}
const describeTask = row => [
  '#' + row.id, row.taskType || row.type || 'task', row.instanceId && 'instance #' + row.instanceId,
  row.status || 'unknown', (row.progress ?? 0) + '%', row.canCancel ? 'can cancel' : '', row.statusMessage, row.errorMessage,
].filter(Boolean).map(textValue).join(' · ')

export function renderToolOutput(name, value, args = {}) {
  if (name === 'resource') {
    const mapped = { 'oneclickvirt://instances/list': 'list_instances', 'oneclickvirt://providers/list': 'list_providers', 'oneclickvirt://system/status': 'get_system_status' }
    if (mapped[args.uri]) return renderToolOutput(mapped[args.uri], value)
  }
  const lines = [], rows = items(value)
  const list = (title, format) => {
    lines.push(title + ': ' + (value?.total ?? rows.length))
    for (const row of rows) lines.push('• ' + format(row))
    if (value?.complete === false) lines.push('Partial result. Scanned ' + value.scanned + ' recent tasks.')
    else if (value?.total > rows.length) lines.push('Page ' + (args.page || 1) + '. Request another page for more results.')
  }
  const image = row => ['#' + row.id, row.name, row.displayName !== row.name && row.displayName, row.architecture, row.instanceType, row.status,
    row.minCpu && 'min CPU ' + row.minCpu, row.minMemoryMB && 'min RAM ' + row.minMemoryMB + ' MB', row.minDiskMB && 'min disk ' + row.minDiskMB + ' MB',
    row.missingMinimums && 'missing resource limits for user creation', row.setupMode && 'setup=' + row.setupMode, row.bootWarning && 'warning=' + row.bootWarning, row.guestBootTimeoutSeconds && 'boot ' + row.guestBootTimeoutSeconds + 's'].filter(Boolean).map(textValue).join(' · ')
  if (name === 'guide') {
    lines.push(value.login, 'Account: ' + value.account + ' · Native host: ' + textValue(value.nativeExecutionHost) + ' · Native workspace: ' + textValue(value.nativeWorkspace) + ' · DSH Remote: ' + textValue(value.remoteWorkspace))
    for (const step of value.steps) lines.push('• ' + step)
  } else if (name === 'list_instances') {
    list('Instances', row => ['#' + row.id, row.alias, row.name, row.providerName, row.instanceType || row.instance_type, row.status, row.cpu + ' CPU / ' + row.memory + ' MB', row.publicIP || row.publicIPv6].filter(Boolean).map(textValue).join(' · '))
  } else if (name === 'list_providers') {
    list('Nodes', row => ['#' + row.id, row.name || row.displayName, row.type || row.providerType, row.architecture, row.status, row.healthStatus,
      'container=' + textValue(row.canCreateContainer === false ? false : row.containerEnabled ?? row.container_enabled), 'vm=' + textValue(row.canCreateVM === false ? false : row.vmEnabled ?? row.vm_enabled),
      ...new Set([row.networkType, ...(row.allowedNetworkTypes || [])])].filter(Boolean).map(textValue).join(' · '))
  } else if (name === 'list_ports') {
    list('Port mappings', row => '#' + row.id + ' · ' + row.protocol + ' ' + row.hostPort + ' → ' + row.guestPort + (row.isSsh || row.isSSH ? ' · SSH' : '') + ' · ' + row.status)
  } else if (name === 'list_snapshots') {
    list('Snapshots', row => ['#' + row.id, row.name, row.status, row.createdAt].filter(Boolean).map(textValue).join(' · '))
  } else if (name === 'tasks') {
    list('Tasks', describeTask)
    if (args.instance_id) for (const row of rows.slice(0, 3)) {
      for (const entry of (row.progressLogs || []).slice(-5)) lines.push('  #' + row.id + ' · ' + textValue(entry.message))
    }
  } else if (name === 'get_task_detail') {
    lines.push(describeTask(value))
    for (const entry of value.progressLogs || []) lines.push('• ' + [entry.time, entry.message].filter(Boolean).map(textValue).join(' · '))
  } else if (name === 'get_instance_detail') {
    lines.push('Instance #' + value.id + ' ' + textValue(value.alias || value.name))
    value = { ...value, instanceType: value.instanceType || value.instance_type || value.type, providerId: value.providerId ?? value.provider_id, providerName: value.providerName || value.provider }
    for (const key of ['name', 'status', 'instanceType', 'osType', 'image', 'providerId', 'providerName', 'providerType', 'cpu', 'memory', 'disk', 'ipAddress', 'publicIP', 'publicIPv6', 'networkType', 'hasSshMapping', 'sshPort', 'expiresAt']) {
      if (value[key] != null && value[key] !== '') lines.push('• ' + label(key) + ': ' + textValue(value[key]) + (['memory', 'disk'].includes(key) ? ' MB' : ''))
    }
  } else if (name === 'get_instance_logs') {
    lines.push(value.message, renderToolOutput('get_instance_detail', value.instance), renderToolOutput('tasks', value.tasks))
  } else if (name === 'list_images') {
    list('Images', image)
  } else if (name === 'catalog') {
    lines.push('Images: ' + value.images.length + (value.total > value.images.length ? ' of ' + value.total + ' · page ' + (args.page || 1) : ''))
    for (const [key, specs] of Object.entries(value.configuration || {})) {
      lines.push(label(key) + ': ' + (specs.map(spec => textValue(spec.id) + ' (' + textValue(spec.name || spec.sizeMB || spec.cores || spec.speedMbps) + ')').join(', ') || 'none available for this account. Check quota and node limits.'))
    }
    for (const row of value.images) lines.push('• ' + image(row))
  } else if (name === 'get_metrics' && (Array.isArray(value) || Array.isArray(value?.metrics))) {
    const metrics = value.metrics || value
    lines.push('Samples: ' + metrics.length)
    for (const row of metrics.slice(-20)) lines.push('• #' + row.instance_id + ' · ' + row.timestamp + ' · CPU ' + row.cpu_percent + '% · memory ' + row.memory_used + '/' + row.memory_total + ' bytes' + (value.disk_monitoring_enabled === false ? '' : ' · disk ' + row.disk_used + '/' + row.disk_total + ' bytes'))
  } else if (name === 'prepare_remote_workspace') {
    lines.push('SSH directory verified for instance #' + value.instanceId, value.title, value.remotePath,
      value.workspaceRegistered ? 'Open it from the DSH workspace list in a new chat. Check the session policy before running commands.' : 'Workspace registration was not confirmed. Open this directory from DSH Remote.',
      'The current chat session and active remote machine were not changed.')
    if (value.mode === 'native') lines.push('Native execution host: ' + value.machineId + ' · sandbox enforcement: ' + value.enforcement,
      value.enforcement === 'none' ? 'Restricted commands are unavailable on this guest. No unrestricted fallback.' : '')
  } else if (name === 'register_exec_host') {
    lines.push('Registered ' + value.name + ' (' + value.handle + '). Select the host in DSH, verify its fingerprint and wait for the connection before running tools. Current chat unchanged.')
  } else if (name === 'unregister_exec_host') {
    lines.push('Disconnected execution host for instance #' + value.instanceId + '.')
  } else if (name === 'cancel_task') {
    lines.push('Cancellation requested for task #' + value.taskId + '. Check tasks to confirm.')
  } else if (['create_instance', 'create_snapshot', 'start_instance', 'stop_instance', 'restart_instance', 'delete_instance'].includes(name)) {
    lines.push('Request accepted. Check tasks and instance status for completion.', ...summary(value))
  } else if (name === 'instance_alias') {
    lines.push('Display alias saved for instance #' + args.instance_id + '.')
  } else if (value && typeof value === 'object') {
    lines.push(...summary(value))
  } else if (value != null) lines.push(textValue(value))
  const text = lines.filter(Boolean).join('\n') || 'No data returned.'
  return text.length > 32000 ? text.slice(0, 31900) + '\nResult truncated. Narrow the search or page size.' : text
}


// Use the host's OpenSSH provider when installed. Other DSH versions keep
// working without shipping a second, potentially incompatible DSH runtime.
async function nativeAdapter(scope) {
  const provider = '@deepseek-ai/dsh-exec-host-ssh'
  // Desktop keeps the official packages in app.asar, outside the user's
  // plugin tree. Use DSH's own installation anchor, including pnpm layouts.
  const anchors = [scope.get?.('profileContext', false)?.installAnchor, import.meta.url]
  if (process.argv[1]) {
    let entry
    try { entry = realpathSync(process.argv[1]) } catch {}
    if (/[/\\]@deepseek-ai[/\\]dsh(?:-web|-desktop-host)?[/\\]lib[/\\]/.test(entry)) anchors.push(entry)
  }
  let entrypoint
  for (const anchor of anchors.filter(Boolean)) {
    const resolve = createRequire(anchor).resolve
    try { entrypoint = createRequire(resolve('@deepseek-ai/dsh-client-ui-exec-host')).resolve(provider); break } catch {}
    try { entrypoint = resolve(provider); break } catch {}
  }
  if (!entrypoint) return
  const ssh = await import(pathToFileURL(entrypoint))
  if (typeof ssh.apply !== 'function' || typeof scope.execHosts?.register !== 'function' || !scope.subprocess) return
  // capabilities() alone cannot ask for SSH trust on DSH 0.4. A constant
  // probe uses the host's own confirmation hook and runs no shell commands.
  const probe = scope.execHosts.define?.(async () => true, {
    result: createRequire(entrypoint)('zod').z.literal(true), handlers: {},
  })
  return {
    connect: probe && (async (machineId, signal, confirm) => {
      const handle = scope.execHosts.handle(machineId)
      await probe(handle, {}, { signal, confirm })
      return scope.execHosts.capabilities(handle, { signal })
    }),
    async register({ machineId, name, host, username, port, linux }) {
      const dir = await mkdtemp(join(tmpdir(), 'ocv-exec-'))
      const configFile = join(dir, 'config')
      let unregister
      const close = async () => {
        try { unregister?.() } finally { await rm(dir, { recursive: true, force: true }) }
      }
      try {
        // Inputs were constrained to host/user tokens and a numeric port.
        // Isolate this alias from user SSH configuration and password prompts.
        await writeFile(configFile, 'Host ' + machineId + '\n  HostName ' + host + '\n  Port ' + port + '\n  User ' + username + '\n  BatchMode yes\n  ForwardAgent no\n', { mode: 0o600, flag: 'wx' })
        ssh.apply({
          execHosts: linux ? sshRegistry(scope.execHosts) : scope.execHosts,
          subprocess: scope.subprocess, logger: scope.logger || console,
          effect: register => { unregister = register() },
        }, {
          handle: machineId, displayName: name, host: machineId, configFile,
          hostKeys: [], connectTimeoutMs: 10000, ssh: ['ssh'], sshKeygen: ['ssh-keygen'], killGraceMs: 2000, maxOutputBytes: 65536,
        })
        if (typeof unregister !== 'function') throw new Error('Provider did not register')
        return close
      } catch {
        await close()
        throw new VirtError('EXEC_REGISTER_FAILED', 'Check the DSH OpenSSH provider and existing execution host registrations')
      }
    },
  }
}


export function apply(ctx, config = {}) {
  if (typeof ctx?.inject !== 'function' || typeof ctx?.effect !== 'function') throw new VirtError('DSH_INCOMPATIBLE', 'Use a DSH version with the native plugin lifecycle API')
  const service = new OneClickVirtService(config)
  service.resolveWorkspace = path => ctx.get?.('workspaceRegistry', false)?.resolveByPath?.(path)
  ctx.effect(() => () => service.dispose())
  ctx.inject(['dshRemote'], scope => {
    const remote = scope.dshRemote
    service.setRemoteApi(remote)
    scope.effect?.(() => () => { if (service.dshRemote === remote) service.setRemoteApi(config.dshRemote) })
  })
  ctx.inject(['execHostOption', 'workspaceRegistry', 'execHostPolicy'], scope => {
    const option = scope.execHostOption, registry = scope.workspaceRegistry
    if (typeof option?.createWorkspace !== 'function' || typeof registry?.create !== 'function' || !scope.execHostPolicy) return
    const native = {
      locate: (handle, path, signal) => option.createWorkspace(handle, path, signal),
      async register(path, title) {
        return await registry.resolveByPath?.(path) || registry.create(path, title)
      },
    }
    service.nativeWorkspace = native
    scope.effect(() => () => { if (service.nativeWorkspace === native) service.nativeWorkspace = null })
  })
  ctx.inject(['execHosts', 'subprocess'], scope => {
    let active = true
    scope.effect(() => () => {
      active = false
      service.execAdapter = config.execAdapter
      return service.clearExecHosts()
    })
    nativeAdapter(scope).then(adapter => { if (active && adapter) service.execAdapter = adapter }).catch(() => {
      if (active) scope.logger?.warn?.('OneClickVirt could not load the native DSH SSH provider. Check the installed Execution Host and DSH versions.')
    })
  })
  ctx.inject(['credentials'], scope => {
    if (typeof scope.credentials?.readRecord === 'function' && typeof scope.credentials?.modifyRecord === 'function') service.store.attach(scope.credentials).catch(() => {})
  })
  ctx.inject(['connection'], scope => {
    if (typeof scope.connection?.fetch?.register !== 'function') return
    service.host.connection = true
    scope.connection.fetch.register({ path: '/api/oneclickvirt.plugin', methods: ['POST'], requestBody: 'buffered', async fetch(request) {
      try {
        if (request.headers.get('content-type')?.split(';')[0].trim().toLowerCase() !== 'application/json') {
          throw new VirtError('INVALID_ARGUMENTS', 'Expected a JSON request', 415)
        }
        const text = await request.text()
        if (text.length > 65536) throw new VirtError('REQUEST_LIMIT', 'Request exceeds 64 KiB')
        const input = JSON.parse(text)
        let data
        if (input.action === 'status') data = await service.status(request.signal)
        else if (input.action === 'login') data = await service.login(input, request.signal)
        else if (input.action === 'logout') data = await service.logout(request.signal)
        else if (input.action === 'captcha') data = await service.captcha(input, request.signal)
        else if (input.action === 'console') data = await service.console(input.instance_id, request.signal)
        else if (input.action === 'terminal_open') data = await service.openTerminal(input, request.signal)
        else if (['terminal_read', 'terminal_input', 'terminal_resize', 'terminal_close'].includes(input.action)) data = await service.terminal(input, request.signal)
        else if (input.action === 'enable_exec') {
          // This shipped bundle has no plugin-manager page. Only the panel
          // can request it, and neither the package nor the profile is input.
          if (input.confirm !== true) throw new VirtError('CONFIRM_REQUIRED', 'Confirm enabling the DSH host service')
          const guest = await service.call('get_instance_detail', { instance_id: input.instance_id }, request.signal)
          if (guest?.id !== input.instance_id || !isLinuxGuest(guest)) throw new VirtError('TERMINAL_UNAVAILABLE', 'Select a Linux instance')
          const manager = ctx.get?.('pluginManager', false)
          if (typeof manager?.setBundleEnabled !== 'function') data = { outcome: 'unavailable' }
          else {
            const result = await manager.setBundleEnabled('@deepseek-ai/dsh-client-ui-exec-host', true)
            data = { outcome: result?.application }
          }
        } else if (input.action === 'native_workspace') {
          // Trust is a short lived panel-only decision. Tool schemas exclude it.
          if (input.confirm !== true) throw new VirtError('CONFIRM_REQUIRED', 'Confirm remote workspace creation')
          data = await service.prepareNativeWorkspace(input.instance_id, input.remote_path, request.signal, { challenge: input.challenge })
        } else if (input.action === 'call') {
          const operation = operations.find(item => item.name === input.name)
          if (!operation) throw new VirtError('UNKNOWN_OPERATION', 'Unknown operation')
          validateArguments(operation.parameters, input.args || {})
          data = await service.call(input.name, input.args || {}, request.signal)
          if (input.name === 'get_instance_detail' && data) data = { ...data, linuxTerminal: isLinuxGuest(data) }
        } else throw new VirtError('UNKNOWN_OPERATION', 'Unknown plugin operation')
        return Response.json({ data }, { headers: { 'Cache-Control': 'no-store' } })
      } catch (error) {
        return Response.json({ error: { code: error instanceof VirtError ? error.code : 'PLUGIN_ERROR', message: error instanceof VirtError ? error.message : 'The operation failed; check deployment connectivity and plugin credential storage' } }, { status: error instanceof VirtError ? error.status : 502, headers: { 'Cache-Control': 'no-store' } })
      }
    } })
  })
  ctx.inject(['tools'], scope => {
    if (typeof scope.tools?.register !== 'function') return
    service.host.tools = true
    for (const operation of [...operations, spec('guide', 'Read the OneClickVirt workflow, account scope and creation examples before managing instances.')]) scope.tools.register({
      name: 'oneclickvirt_' + operation.name, description: operation.description,
      // These operations use the controller API and explicit instance IDs.
      // A selected SSH workspace must not redirect API credentials to a guest
      // or cause DSH to reject the tool as local-only (HOST_UNSUPPORTED).
      host: 'independent',
      parameters: operation.parameters,
      output: { schema: {}, render: (args, value) => [{ type: 'text', text: renderToolOutput(operation.name, value, args) }] },
      isConcurrencySafe: () => operation.safe,
      execute: async (args, exec = {}) => {
        validateArguments(operation.parameters, args)
        if (exec.signal?.aborted) throw exec.signal.reason
        if (operation.name === 'guide') {
          const status = await service.status(exec.signal)
          return { ...guide(), account: status.user?.userType || 'signed out', nativeExecutionHost: status.execHostAvailable, nativeWorkspace: status.nativeWorkspaceAvailable, remoteWorkspace: status.remoteWorkspaceAvailable }
        }
        return service.call(operation.name, args, exec.signal)
      },
    })
  })
}
