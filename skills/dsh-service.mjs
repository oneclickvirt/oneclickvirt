import { isIP } from 'node:net'
import { createHash, randomUUID } from 'node:crypto'
import os from 'node:os'
import { SessionStore } from './dsh-store.mjs'

export const VERSION = 'v20270102-151942'
const ADMIN_ROLES = new Set(['admin', 'normal_admin', 'super_admin'])
// Public health checks need no grant. User tokens may only name routes below
// /user/. The controller binds DELETE to the authenticated device token's ID.
function deviceScopes(role) {
  const admin = ADMIN_ROLES.has(role)
  const area = admin ? 'admin' : 'user'
  const scopes = [
    'GET /api/v1/user/info', 'GET /api/v1/user/providers', 'GET /api/v1/user/images/filtered', 'GET /api/v1/user/instance-config',
    'DELETE /api/v1/user/api-tokens/*',
    `GET /api/v1/${area}/dashboard`, `GET /api/v1/${area}/tasks`, `/api/v1/${area}/instances`,
    `POST /api/v1/${area}/tasks/*`,
  ]
  if (admin) {
    scopes.push('GET /api/v1/admin/providers', 'POST /api/v1/admin/providers/*', 'GET /api/v1/config')
    if (role === 'admin') scopes.push('GET /api/v1/admin/system-images')
  } else scopes.push('GET /api/v1/user/instance-type-permissions')
  return scopes
}
const secretKey = /(?:^config$|^userData$|^cloudInit$|weburl|consoleurl|passphrase|credential|sshconfig|password|passwd|privatekey|sshkey|secret|token|apikey|accesskey|authorization|cookie|taskdata)/i
export class VirtError extends Error {
  constructor(code, message, status = 400) { super(message); this.code = code; this.status = status }
}
export function redact(value, secrets = []) {
  if (Array.isArray(value)) return value.map(item => redact(item, secrets))
  if (value && typeof value === 'object') return Object.fromEntries(Object.entries(value).map(([key, item]) => {
    if (key === 'progressLogs') {
      let entries = item
      if (typeof item === 'string') { try { entries = JSON.parse(item) } catch { entries = [] } }
      // Never send serialized command lines or output to the client or model.
      return [key, Array.isArray(entries) ? entries.slice(-100).map(row => ({
        time: typeof row?.t === 'string' ? row.t.slice(0, 24) : '',
        progress: Number.isFinite(row?.p) ? row.p : undefined,
        message: redact(String(row?.m ?? row?.message ?? '').slice(0, 512), secrets),
      })).filter(row => row.message) : []]
    }
    return [key, secretKey.test(key.replace(/[_-]/g, '')) ? '[redacted]' : redact(item, secrets)]
  }))
  if (typeof value === 'string') {
    for (const secret of secrets) if (secret) value = value.split(secret).join('[redacted]')
    value = value.replace(/(\/console\/web\/)[^/?#\s]+/g, '$1[redacted]')
      .replace(/((?:password|passwd|token|api[_-]?key|authorization|cookie|secret)\s*["']?\s*[:=]\s*["']?(?:Bearer\s+)?)[^\s,"'&}]+/gi, '$1[redacted]')
  }
  return value
}
export function baseAddress(value, allowHTTP = false) {
  let url
  try { url = new URL(value) } catch { throw new VirtError('INVALID_URL', 'Enter the OneClickVirt deployment URL') }
  if (url.username || url.password || url.search || url.hash || !['https:', 'http:'].includes(url.protocol)) throw new VirtError('INVALID_URL', 'Use an HTTP(S) deployment URL without credentials, query or fragment')
  if (url.protocol === 'http:' && !['localhost', '127.0.0.1', '[::1]'].includes(url.hostname) && !allowHTTP) throw new VirtError('HTTPS_REQUIRED', 'Use HTTPS or explicitly allow HTTP for this deployment')
  return (url.origin + url.pathname.replace(/\/(?:api(?:\/v1)?)\/?$/, '').replace(/\/+$/, ''))
}
// Match the controller's Linux families. Older imports may only have an image name.
export function isLinuxGuest(guest) {
  const os = String(guest?.osType || guest?.os_type || '').trim()
  const name = /^(?:unknown|other)?$/i.test(os) ? guest?.image : os
  return /(?:^|[\s_:/.-])(?:linux|ubuntu|debian|alpine(?:linux)?|arch(?:linux)?|rocky(?:linux)?|alma(?:linux)?|open-?(?:euler|wrt|suse)|sles|suse|oracle(?:linux)?|fedora|centos|gentoo|kali|rhel|redhat|nixos|void|amazonlinux|devuan)(?=$|[0-9\s_:/.-])/i.test(name || '')
}
const positive = (value, name) => { if (!Number.isSafeInteger(value) || value < 1) throw new VirtError('INVALID_ARGUMENTS', name + ' must be a positive integer'); return value }
const integer = (value, fallback, maximum) => value === undefined ? fallback : Math.min(positive(value, 'value'), maximum)
const matching = (record, session) => record?.kind === 'grant' && record.payload?.id === session?.id && record.payload?.token === session?.token
const identity = data => {
  const user = data?.user || data
  if (!Number.isSafeInteger(user?.id) || user.id < 1 || typeof user.username !== 'string' || !['user', ...ADMIN_ROLES].includes(user.userType)) throw new VirtError('INVALID_RESPONSE', 'The server did not return a supported OneClickVirt account', 502)
  return { id: user.id, username: user.username, userType: user.userType }
}

// Image URLs may include download credentials. Keep only selection fields.
const imageFields = new Set(['id', 'name', 'displayName', 'providerType', 'instanceType', 'osType', 'osVersion', 'version', 'architecture', 'status', 'isActive', 'minCpu', 'minMemoryMB', 'minDiskMB', 'setupMode', 'bootWarning', 'imageImportTimeoutSeconds', 'instanceInitTimeoutSeconds', 'guestBootTimeoutSeconds'])
const catalogImage = image => Object.fromEntries(Object.entries(image).filter(([key]) => imageFields.has(key)))

function imageWithLimits(row, profiles) {
  const image = catalogImage(row)
  const candidates = profiles.filter(item => item.instanceType === image.instanceType && item.osType === image.osType)
  // The controller already filtered out images incompatible with this node.
  // Multiple Android runtimes have different minimum CPU and disk requirements.
  const tag = String(row.imageUrl || row.name).split('?')[0].toLowerCase()
  const variant = /budtmo\/docker-android|android-emulator-/.test(tag) ? 'kvm-emulator' :
    'redroid' + (tag.includes('16.0.0') ? '-16' : '') + (tag.includes('_64only') ? '-64only' : '')
  const profile = candidates.length === 1 ? candidates[0] : candidates.find(item => item.variant === variant)
  if (profile) for (const key of ['minCpu', 'minMemoryMB', 'minDiskMB']) image[key] = Math.max(image[key] || 0, profile[key] || 0)
  // Some older controllers omit these keys. Only a reported zero is a
  // known missing requirement on the ordinary-user creation route.
  if (image.minMemoryMB === 0 || image.minDiskMB === 0) image.missingMinimums = true
  return image
}

export class OneClickVirtService {
  constructor(config = {}) {
    this.store = config.store || new SessionStore(config.stateDir)
    this.fetch = config.fetch || globalThis.fetch
    this.session = null; this.revision = 0; this.restoring = null; this.closed = false; this.signedOut = false
    this.controllers = new Set(); this.connectionError = ''; this.pending = null; this.host = { tools: false, connection: false }
    this.environment = config.environment || process.env
    this.connecting = new Set()
    this.execRegistrations = new Map()
    this.terminals = new Map()
    this.execAdapter = config.execAdapter
    this.nativeWorkspace = config.nativeWorkspace
    this.trustChallenges = new Map()
    this.resolveWorkspace = config.resolveWorkspace
    this.dshRemote = null
    this.setRemoteApi(config.dshRemote)
  }
  setRemoteApi(api) {
    this.dshRemote = api?.apiVersion === 1 && typeof api.listMachines === 'function' && typeof api.upsertMachine === 'function' && typeof api.pickRemoteWorkspace === 'function' && typeof api.removeMachine === 'function'
      ? api
      : null
  }
  get nativeAvailable() { return Boolean(this.execAdapter?.connect && this.nativeWorkspace) }
  get admin() { return ADMIN_ROLES.has(this.session?.user.userType) }
  snapshot() {
    const session = this.session
    return { version: VERSION, connected: Boolean(session), baseUrl: session?.baseUrl || '', user: session?.user || null, admin: this.admin, persistent: Boolean(session?.persistent), credentialStore: this.store.kind, connectionError: this.connectionError, nativeWorkspaceAvailable: this.nativeAvailable, remoteWorkspaceAvailable: Boolean(this.dshRemote), execHostAvailable: Boolean(this.execAdapter), execHostInstances: [...this.execRegistrations.keys()], host: this.host }
  }
  async status(signal) {
    try { await this.restore(signal) } catch (error) { if (signal?.aborted) throw error; this.connectionError = error.code || 'CONNECTION_FAILED' }
    return this.snapshot()
  }
  async exchange(session, route, method = 'GET', body, signal) {
    if (this.closed) throw new VirtError('CLOSED', 'The plugin has stopped')
    const pathname = route.split('?')[0]
    if (!/^\/[a-zA-Z0-9/_-]+$/.test(pathname) || pathname.includes('..') || pathname.includes('//') || /[\r\n#]/.test(route)) throw new VirtError('INVALID_PATH', 'Invalid API route')
    const controller = new AbortController(); this.controllers.add(controller)
    let response
    try {
      response = await this.fetch(session.baseUrl + '/api/v1' + route, {
        method, redirect: 'error', credentials: 'omit',
        headers: { Accept: 'application/json', ...(body === undefined ? {} : { 'Content-Type': 'application/json' }), ...(session.token ? { Authorization: 'Bearer ' + session.token } : {}) },
        ...(body === undefined ? {} : { body: JSON.stringify(body) }),
        signal: AbortSignal.any([controller.signal, AbortSignal.timeout(45000), ...(signal ? [signal] : [])]),
      })
      const reader = response.body?.getReader(), chunks = []; let length = 0
      if (reader) {
        try { for (;;) { const part = await reader.read(); if (part.done) break; length += part.value.byteLength; if (length > 4 * 1024 * 1024) throw new VirtError('RESPONSE_LIMIT', 'The response exceeds 4 MiB; use smaller pages', 502); chunks.push(part.value) } }
        finally { await reader.cancel().catch(() => {}) }
      }
      let result
      try { result = JSON.parse(Buffer.concat(chunks).toString('utf8')) } catch { throw new VirtError('INVALID_RESPONSE', 'The deployment did not return JSON; check its URL and proxy', 502) }
      if (!response.ok || (typeof result.code === 'number' && result.code !== 200 && result.code !== 0)) {
        const unauthorized = response.status === 401 || result.code === 401
        if (unauthorized) throw new VirtError('UNAUTHORIZED', 'The login has expired or was revoked; sign in again', 401)
        let message = typeof result.msg === 'string' ? result.msg.slice(0, 300) : 'OneClickVirt rejected this operation'
        // Validation and quota responses carry the actionable reason in details.
        if ([400, 409, 422].includes(response.status) && typeof result.details === 'string' && result.details.trim()) {
          message = result.details.trim().slice(0, 500)
        }
        for (const secret of [session.token, body?.password, body?.token]) if (secret) message = message.split(secret).join('[redacted]')
        throw new VirtError(response.status === 403 ? 'FORBIDDEN' : 'API_ERROR', redact(message), response.status >= 400 ? response.status : 400)
      }
      return { data: Object.hasOwn(result, 'data') ? result.data : result, refreshed: response.headers.get('X-New-Token') || '' }
    } catch (error) {
      if (error instanceof VirtError) throw error
      if (signal?.aborted || controller.signal.aborted) throw new VirtError('CANCELLED', method === 'GET' ? 'Request cancelled' : 'Request cancelled; check tasks before repeating the operation')
      throw new VirtError('CONNECTION_FAILED', method === 'GET' ? 'Cannot reach OneClickVirt; the saved login was kept' : 'The response was interrupted; check tasks before repeating the operation', 502)
    } finally { this.controllers.delete(controller) }
  }
  async persist(session, expected = session) {
    if (!session.persistent) return
    const revision = this.revision
    await this.store.modify(async record => {
      if (this.closed || revision !== this.revision || this.session?.id !== session.id) return undefined
      if (expected && !matching(record, expected)) throw new VirtError('SESSION_CHANGED', 'Login changed in another DSH process; reopen this page')
      return { kind: 'grant', payload: session }
    })
  }
  async restore(signal) {
    if (this.signedOut) return null
    if (this.pending) throw new VirtError('AUTH_IN_PROGRESS', 'Sign-in is still being verified; try again afterwards')
    if (this.session) return this.session
    if (this.restoring) { await this.restoring; return this.session }
    const revision = this.revision
    this.restoring = (async () => {
      const record = await this.store.read(), stored = record?.kind === 'grant' && record.payload
      let candidate = stored && !stored.signedOut && typeof stored.token === 'string' && stored.token ? { ...stored } : null
      if (!candidate && !stored?.signedOut && this.environment.ONE_CLICK_VIRT_API_URL && this.environment.ONE_CLICK_VIRT_API_TOKEN) candidate = { id: randomUUID(), baseUrl: baseAddress(this.environment.ONE_CLICK_VIRT_API_URL, this.environment.ONE_CLICK_VIRT_ALLOW_HTTP === 'true'), token: this.environment.ONE_CLICK_VIRT_API_TOKEN, persistent: false }
      if (!candidate) return
      candidate.baseUrl = baseAddress(candidate.baseUrl, candidate.allowHTTP === true)
      try {
        const result = await this.exchange(candidate, '/user/info', 'GET', undefined, signal)
        if (this.closed || revision !== this.revision || signal?.aborted) return
        const before = { ...candidate }
        if (candidate.persistent && !matching(await this.store.read(), candidate)) throw new VirtError('SESSION_CHANGED', 'Login changed in another DSH process; reopen this page')
        if (this.closed || revision !== this.revision || signal?.aborted) return
        candidate.user = identity(result.data)
        if (result.refreshed) candidate.token = result.refreshed
        this.session = candidate; this.connectionError = ''
        if (result.refreshed) await this.persist(candidate, before)
      } catch (error) {
        if (error.status === 401 && revision === this.revision) await this.store.modify(async current => matching(current, candidate) ? { kind: 'grant', payload: { signedOut: true, id: candidate.id } } : undefined)
        throw error
      }
    })()
    try { await this.restoring } finally { this.restoring = null }
    return this.session
  }
  async login(input, signal) {
    const baseUrl = baseAddress(input.baseUrl, input.allowHTTP === true), revision = ++this.revision
    if (!['password', 'token'].includes(input.mode)) throw new VirtError('INVALID_ARGUMENTS', 'Choose password or API token sign-in')
    const initial = await this.store.read(), previous = this.session || (initial?.kind === 'grant' && !initial.payload?.signedOut ? initial.payload : null)
    const candidate = { id: randomUUID(), baseUrl, allowHTTP: input.allowHTTP === true, token: '', persistent: input.remember !== false }
    this.closeTerminals()
    this.pending = candidate
    let owned
    try {
      if (input.mode === 'token') {
        if (typeof input.token !== 'string' || !input.token.trim() || input.token.length > 8192 || /\s/.test(input.token.trim())) throw new VirtError('INVALID_ARGUMENTS', 'Enter an API token')
        candidate.token = input.token.trim()
      } else {
        if (typeof input.username !== 'string' || typeof input.password !== 'string' || !input.username || !input.password) throw new VirtError('INVALID_ARGUMENTS', 'Enter your username and password')
        const result = await this.exchange(candidate, '/auth/login', 'POST', { username: input.username, password: input.password, captchaId: input.captchaId || '', captcha: input.captcha || '', loginType: 'username' }, signal)
        if (typeof result.data?.token !== 'string' || !result.data.token) throw new VirtError('INVALID_RESPONSE', 'The server did not return a login token', 502)
        candidate.token = result.data.token
      }
      const verified = await this.exchange(candidate, '/user/info', 'GET', undefined, signal)
      candidate.user = identity(verified.data)
      if (verified.refreshed) candidate.token = verified.refreshed
      if (input.mode === 'password' && candidate.persistent) {
        let result
        try { result = await this.exchange(candidate, '/user/api-tokens', 'POST', { name: 'DSH OneClickVirt · ' + os.hostname().slice(0, 60), expireDays: 0, scopes: deviceScopes(candidate.user.userType) }, signal) }
        catch (error) { if (error.code === 'API_ERROR') throw new VirtError('DEVICE_TOKEN_FAILED', 'Cannot create a persistent device token (check the account token limit). Use an existing API token, or turn off Remember sign-in.'); throw error }
        if (!result.data?.token || !Number.isSafeInteger(result.data.id)) throw new VirtError('INVALID_RESPONSE', 'Cannot create a device login token; use an existing API token instead', 502)
        owned = { ...candidate, token: result.data.token, ownedTokenId: result.data.id }
        candidate.token = owned.token; candidate.ownedTokenId = owned.ownedTokenId
      }
      if (this.closed || revision !== this.revision || signal?.aborted) throw new VirtError('SESSION_CHANGED', 'The sign-in was cancelled or replaced')
      if (candidate.persistent) await this.store.modify(async record => {
        if (revision !== this.revision || this.closed) throw new VirtError('SESSION_CHANGED', 'The sign-in was cancelled or replaced')
        if (JSON.stringify(record) !== JSON.stringify(initial)) throw new VirtError('SESSION_CHANGED', 'Login changed in another DSH process; try again')
        return { kind: 'grant', payload: candidate }
      })
      else await this.store.modify(async record => {
        if (revision !== this.revision || this.closed || JSON.stringify(record) !== JSON.stringify(initial)) throw new VirtError('SESSION_CHANGED', 'Login changed while signing in; try again')
        return { kind: 'grant', payload: { signedOut: true, id: candidate.id } }
      })
      if (revision !== this.revision || this.closed) throw new VirtError('SESSION_CHANGED', 'The sign-in was cancelled or replaced')
      await this.clearExecHosts()
      if (revision !== this.revision || this.closed) throw new VirtError('SESSION_CHANGED', 'Login changed')
      this.session = candidate; this.signedOut = false; this.connectionError = ''
      if (previous?.ownedTokenId && previous.token !== candidate.token) await this.exchange(previous, '/user/api-tokens/' + previous.ownedTokenId, 'DELETE').catch(() => {})
      return this.snapshot()
    } catch (error) {
      await this.store.modify(async record => matching(record, candidate) ? { kind: 'grant', payload: { signedOut: true, id: candidate.id } } : undefined).catch(() => {})
      if (owned) await this.exchange(owned, '/user/api-tokens/' + owned.ownedTokenId, 'DELETE').catch(() => {})
      throw error
    } finally { if (this.pending?.id === candidate.id) this.pending = null }
  }
  async captcha(input, signal) {
    const result = await this.exchange({ baseUrl: baseAddress(input.baseUrl, input.allowHTTP === true) }, '/auth/captcha', 'GET', undefined, signal)
    const data = result.data || {}, image = data.picPath || data.imageData || ''
    return { captchaId: data.captchaId || '', image: /^data:image\/(?:png|jpeg|gif|webp);base64,[a-zA-Z0-9+/=]+$/.test(image) ? image : '' }
  }
  async logout(signal) {
    ++this.revision
    this.signedOut = true
    this.closeTerminals()
    const current = this.session, pending = this.pending
    this.pending = null
    this.session = null; this.connectionError = ''
    for (const controller of this.controllers) controller.abort()
    await this.clearExecHosts()
    const stored = await this.store.read()
    const saved = stored?.kind === 'grant' && !stored.payload?.signedOut ? stored.payload : null
    const previous = saved?.id === pending?.id ? saved : current || saved
    await this.store.modify(async record => !previous || matching(record, previous) ? { kind: 'grant', payload: { signedOut: true, id: previous?.id || randomUUID() } } : undefined)
    let revoked = true
    if (previous?.ownedTokenId) { try { await this.exchange(previous, '/user/api-tokens/' + previous.ownedTokenId, 'DELETE', undefined, signal) } catch { revoked = false } }
    return { ...this.snapshot(), remoteTokenRevoked: revoked }
  }
  async request(route, method, body, signal, requireAdmin = false, options = {}) {
    await this.restore(signal)
    const session = this.session, revision = this.revision
    if (!session) throw new VirtError('LOGIN_REQUIRED', 'Sign in from the OneClickVirt page; never send passwords or tokens in chat', 401)
    if (session.persistent && !matching(await this.store.read(), session)) {
      this.session = null; ++this.revision; this.closeTerminals(); await this.clearExecHosts()
      throw new VirtError('SESSION_CHANGED', 'Login changed in another DSH process; reopen this page')
    }
    if (requireAdmin && !this.admin) throw new VirtError('FORBIDDEN', 'This operation requires an administrator account', 403)
    try {
      const result = await this.exchange(session, route, method, body, signal)
      if (revision !== this.revision || this.session?.id !== session.id) throw new VirtError('SESSION_CHANGED', 'Login changed while this request was running; refresh before continuing')
      if (result.refreshed && this.session.token === session.token) {
        const next = { ...session, token: result.refreshed }
        this.session = next; await this.persist(next, session)
      }
      this.connectionError = ''
      // Error strings and serialized progress logs are not always structured
      // fields. Also scrub the current credential from all returned strings.
      return options.raw === true ? result.data : redact(result.data, [session.token])
    } catch (error) {
      if (error.status === 401 && revision === this.revision && this.session?.id === session.id && this.session.token === session.token) {
        this.session = null
        this.closeTerminals()
        await this.clearExecHosts()
        await this.store.modify(async record => matching(record, session) ? { kind: 'grant', payload: { signedOut: true, id: session.id } } : undefined)
      }
      throw error
    }
  }
  async optionalRead(path, signal) {
    try { return await this.request(path, 'GET', undefined, signal) }
    catch (error) {
      // Existing device grants can predate permissions and capability reads.
      if (error.status === 403 || error.status === 404) return null
      throw error
    }
  }
  async call(name, args = {}, signal) {
    await this.restore(signal)
    const area = this.admin ? 'admin' : 'user'
    const id = () => positive(args.instance_id, 'instance_id')
    const query = () => new URLSearchParams({ page: String(integer(args.page, 1, 100000)), pageSize: String(integer(args.pageSize, 20, 100)), ...(args.name ? { name: String(args.name).slice(0, 128) } : {}), ...(args.status ? { status: String(args.status).slice(0, 30) } : {}) }).toString()
    if (['prepare_remote_workspace', 'register_exec_host', 'unregister_exec_host', 'cancel_task', 'create_snapshot'].includes(name) && args.confirm !== true) throw new VirtError('CONFIRM_REQUIRED', 'Confirm the selected target before proceeding')
    if (name === 'prepare_remote_workspace') {
      if (args.mode === 'native' && args.use_password) throw new VirtError('INVALID_ARGUMENTS', 'Native DSH requires SSH keys or agent')
      if (args.mode === 'native' || (!args.mode && !args.use_password && this.nativeAvailable)) return this.prepareNativeWorkspace(id(), args.remote_path, signal)
      return this.prepareRemoteWorkspace(id(), args.remote_path, signal, args.use_password === true)
    }
    if (name === 'register_exec_host') return this.registerExecHost(id(), signal)
    if (name === 'unregister_exec_host') {
      if (this.connecting.has(id())) throw new VirtError('REMOTE_BUSY', 'This execution host is connecting')
      if (!this.execRegistrations.has(id())) throw new VirtError('EXEC_NOT_REGISTERED', 'This execution host is not registered')
      await this.clearExecHosts(id())
      return { instanceId: id(), registered: false }
    }
    if (name === 'list_ports') {
      const result = await this.request('/' + area + '/instances/' + id() + (this.admin ? '/port-mappings' : '/ports'), 'GET', undefined, signal)
      const list = Array.isArray(result) ? result : result?.list || []
      return { list, total: list.length, publicIP: result?.publicIP }
    }
    if (name === 'list_snapshots') return this.request('/' + area + '/instances/' + id() + '/snapshots?' + query(), 'GET', undefined, signal)
    if (name === 'create_snapshot') {
      const snapshotName = args.name?.trim()
      if (!snapshotName || Array.from(snapshotName).length > 128) throw new VirtError('INVALID_ARGUMENTS', 'Enter a snapshot name of up to 128 characters')
      const data = await this.request('/' + area + '/instances/' + id() + '/snapshots', 'POST', { name: snapshotName }, signal)
      return { instanceId: id(), taskId: data?.task?.id ?? data?.taskId, status: data?.task?.status ?? data?.status }
    }
    if (name === 'get_task_detail') return this.request('/admin/tasks/' + positive(args.task_id, 'task_id'), 'GET', undefined, signal, true)
    if (name === 'cancel_task') {
      const taskId = positive(args.task_id, 'task_id')
      await this.request('/' + area + '/tasks/' + taskId + '/cancel', 'POST', {}, signal)
      return { taskId, cancellationRequested: true }
    }
    if (name === 'list_instances') return this.request('/' + area + '/instances?' + query(), 'GET', undefined, signal)
    if (name === 'get_instance_detail') return this.request('/' + area + '/instances/' + id(), 'GET', undefined, signal)
    if (name === 'list_images') {
      if (this.session?.user.userType !== 'admin') throw new VirtError('FORBIDDEN', 'The global image catalog requires a super administrator account', 403)
      if (args.instance_type && !['container', 'vm'].includes(args.instance_type)) throw new VirtError('INVALID_ARGUMENTS', 'Choose container or vm')
      const params = new URLSearchParams({ page: String(integer(args.page, 1, 100000)), pageSize: String(integer(args.pageSize, 20, 100)) })
      for (const [key, value] of [['search', args.search], ['providerType', args.provider_type], ['instanceType', args.instance_type], ['osType', args.os_type], ['architecture', args.architecture]]) {
        if (value) params.set(key, String(value).slice(0, 128))
      }
      const data = await this.request('/admin/system-images?' + params, 'GET', undefined, signal)
      const list = (data?.list || []).map(catalogImage)
      return { list, total: data.total, page: data.page, pageSize: data.pageSize }
    }
    if (name === 'list_providers') {
      if (this.admin) return this.request('/admin/providers?' + query(), 'GET', undefined, signal)
      const result = await this.request('/user/providers/available', 'GET', undefined, signal)
      const permissions = await this.optionalRead('/user/instance-type-permissions', signal)
      const list = (Array.isArray(result) ? result : result?.list || []).map(row => ({
        ...row,
        canCreateContainer: permissions?.canCreateContainer, canCreateVM: permissions?.canCreateVM,
      }))
      return Array.isArray(result) ? list : { ...result, list }
    }
    if (name === 'get_system_status') {
      const data = await this.request('/' + area + '/dashboard', 'GET', undefined, signal)
      // The controller can include full user profiles. Dashboard cards only
      // need counts and the identifiers on the recent-users list.
      if (data && typeof data === 'object') {
        delete data.user
        if (Array.isArray(data.recentUsers)) data.recentUsers = data.recentUsers.map(({ id, username, createdAt }) => ({ id, username, createdAt }))
      }
      return data
    }
    if (name === 'health_check') return this.request('/admin/providers/' + positive(args.provider_id, 'provider_id') + '/health-check', 'POST', {}, signal, true)
    if (['start_instance', 'stop_instance', 'restart_instance', 'delete_instance'].includes(name)) {
      const action = name.split('_')[0], instance = id()
      if (action === 'delete' && args.confirm !== true) throw new VirtError('CONFIRM_REQUIRED', 'Confirm the exact instance before deleting it')
      if (action === 'delete') { this.closeTerminals(instance); await this.clearExecHosts(instance) }
      if (this.admin) return this.request('/admin/instances/' + instance + (action === 'delete' ? '' : '/action'), action === 'delete' ? 'DELETE' : 'POST', action === 'delete' ? undefined : { action }, signal)
      return this.request('/user/instances/action', 'POST', { instanceId: instance, action }, signal)
    }
    if (name === 'create_instance') {
      const provider = positive(args.provider_id, 'provider_id')
      if (!['container', 'vm'].includes(args.instance_type)) throw new VirtError('INVALID_ARGUMENTS', 'Choose container or vm')
      if (this.admin) {
        if (typeof args.image !== 'string' || !args.image.trim()) throw new VirtError('INVALID_ARGUMENTS', 'Select an image from the provider catalog')
        return this.request('/admin/instances', 'POST', { provider_id: provider, instance_type: args.instance_type, image: args.image, cpu: positive(args.cpu, 'cpu'), memory: positive(args.memory, 'memory'), disk: positive(args.disk, 'disk'), ...(args.name ? { name: String(args.name).slice(0, 128) } : {}), ...(args.network_type ? { network_type: args.network_type } : {}), ...(args.bandwidth ? { bandwidth: positive(args.bandwidth, 'bandwidth') } : {}), ...(args.user_id ? { userId: positive(args.user_id, 'user_id') } : {}) }, signal)
      }
      for (const key of ['cpu_id', 'memory_id', 'disk_id', 'bandwidth_id']) if (typeof args[key] !== 'string' || !args[key]) throw new VirtError('INVALID_ARGUMENTS', 'Read the instance catalog and select ' + key)
      return this.request('/user/instances', 'POST', { providerId: provider, imageId: positive(args.image_id, 'image_id'), cpuId: args.cpu_id, memoryId: args.memory_id, diskId: args.disk_id, bandwidthId: args.bandwidth_id, description: String(args.description || ''), ...(args.network_type ? { networkType: args.network_type } : {}) }, signal)
    }
    if (name === 'instance_alias') {
      if (typeof args.alias !== 'string' || Array.from(args.alias).length > 128) throw new VirtError('INVALID_ARGUMENTS', 'The alias may contain at most 128 characters')
      return this.request('/' + area + '/instances/' + id() + '/alias', 'PUT', { alias: args.alias }, signal)
    }
    if (name === 'get_metrics') {
      if (args.instance_id !== undefined) return this.request('/' + area + '/instances/' + id() + '/monitoring/resources?hours=' + integer(args.hours, 24, 168), 'GET', undefined, signal)
      if (args.provider_id !== undefined) return this.request('/admin/providers/' + positive(args.provider_id, 'provider_id') + '/monitoring/resources', 'GET', undefined, signal, true)
      return this.call('get_system_status', {}, signal)
    }
    if (name === 'get_instance_logs') {
      const detail = await this.call('get_instance_detail', { instance_id: id() }, signal)
      return { available: false, instance_id: args.instance_id, message: 'Guest log retrieval is not exposed by this OneClickVirt HTTP API. Instance state and task errors are available for troubleshooting.', instance: detail, tasks: await this.call('tasks', { instance_id: args.instance_id }, signal) }
    }
    if (name === 'catalog') {
      const provider = positive(args.provider_id, 'provider_id'), type = args.instance_type || 'container'
      if (!['container', 'vm'].includes(type)) throw new VirtError('INVALID_ARGUMENTS', 'Choose container or vm')
      const images = await this.request('/user/images/filtered?provider_id=' + provider + '&instance_type=' + type, 'GET', undefined, signal)
      const configuration = await this.request('/user/instance-config?provider_id=' + provider, 'GET', undefined, signal)
      const rows = Array.isArray(images) ? images : images?.list || []
      const specs = Object.fromEntries(['cpuSpecs', 'memorySpecs', 'diskSpecs', 'bandwidthSpecs'].map(key => [key, configuration?.[key] || []]))
      const capabilities = await this.optionalRead('/user/providers/' + provider + '/capabilities', signal)
      const profiles = Array.isArray(capabilities?.guestProfiles) ? capabilities.guestProfiles : []
      const full = !this.admin && capabilities?.[type === 'vm' ? 'availableVMSlots' : 'availableContainerSlots'] === 0
      const disabled = Array.isArray(capabilities?.supportedTypes) && !capabilities.supportedTypes.includes(type)
      const search = (args.search || '').trim().toLowerCase()
      const available = full || disabled ? [] : rows.filter(image => image.isActive !== false && image.status !== 'inactive' &&
        (!image.instanceType || image.instanceType === type) &&
        (!search || [image.name, image.displayName, image.osType, image.architecture].join(' ').toLowerCase().includes(search)))
      const start = (integer(args.page, 1, 100000) - 1) * integer(args.pageSize, 20, 100)
      const selected = args.page || args.pageSize ? available.slice(start, start + integer(args.pageSize, 20, 100)) : available
      return { images: selected.map(image => imageWithLimits(image, profiles)), total: available.length, configuration: specs }
    }
    if (name === 'tasks') {
      if (args.instance_id === undefined) return this.request('/' + area + '/tasks?' + query(), 'GET', undefined, signal)
      // Filter a bounded set for compatibility with user task lists and older
      // controllers that do not support filtering by instance ID.
      const instanceId = id(), list = []; let scanned = 0, total = 0
      const status = args.status ? '&status=' + encodeURIComponent(args.status) : ''
      for (let page = 1; page <= 10; page++) {
        const result = await this.request('/' + area + '/tasks?page=' + page + '&pageSize=100' + status + (this.admin ? '&instanceId=' + instanceId : ''), 'GET', undefined, signal)
        const rows = Array.isArray(result) ? result : result?.list || []
        total = result?.total ?? rows.length; scanned += rows.length
        list.push(...rows.filter(row => (row.instanceId ?? row.instance_id) === instanceId))
        if (!rows.length || scanned >= total) break
      }
      return { list, total: list.length, scanned, complete: scanned >= total }
    }
    if (name === 'resource') {
      const routes = { 'oneclickvirt://health/status': '/health', 'oneclickvirt://config/system': '/config?scope=admin' }
      const calls = { 'oneclickvirt://instances/list': 'list_instances', 'oneclickvirt://providers/list': 'list_providers', 'oneclickvirt://system/status': 'get_system_status' }
      if (calls[args.uri]) return this.call(calls[args.uri], {}, signal)
      if (routes[args.uri]) return this.request(routes[args.uri], 'GET', undefined, signal, args.uri.endsWith('/system'))
      throw new VirtError('INVALID_ARGUMENTS', 'Unknown OneClickVirt resource')
    }
    throw new VirtError('UNKNOWN_OPERATION', 'Unknown OneClickVirt operation')
  }
  async console(instanceId, signal) {
    await this.restore(signal)
    const area = this.admin ? 'admin' : 'user'
    const data = await this.request('/' + area + '/instances/' + positive(instanceId, 'instance_id') + '/console', 'GET', undefined, signal, false, { raw: true })
    const capabilities = Array.isArray(data?.capabilities) ? data.capabilities.map(item => ({
      protocol: typeof item?.protocol === 'string' ? item.protocol : 'unsupported',
      available: item?.available === true,
      repairable: item?.repairable === true,
      terminal: item?.terminal === true,
      reason: typeof item?.reason === 'string' ? item.reason.slice(0, 500) : '',
      ...(typeof item?.webURL === 'string' ? { webURL: item.webURL } : {}),
      ...(typeof item?.webExpiresAt === 'string' ? { webExpiresAt: item.webExpiresAt } : {}),
    })) : []
    return {
      protocol: typeof data?.protocol === 'string' ? data.protocol : 'unsupported',
      protocols: Array.isArray(data?.protocols) ? data.protocols.filter(value => typeof value === 'string') : [],
      capabilities,
      reason: typeof data?.reason === 'string' ? data.reason.slice(0, 500) : '',
    }
  }
  // Only the panel can create and drive a terminal. Never return a controller
  // credential, shell command, or upstream URL to the renderer or chat tools.
  async openTerminal(input, signal) {
    await this.restore(signal)
    const id = positive(input.instance_id, 'instance_id'), protocol = input.protocol
    const session = this.session, revision = this.revision
    const route = '/' + (this.admin ? 'admin' : 'user') + '/instances/' + id
    const guest = await this.request(route, 'GET', undefined, signal)
    if (guest?.id !== id) throw new VirtError('INVALID_RESPONSE', 'Unexpected instance')
    if (!isLinuxGuest(guest)) throw new VirtError('TERMINAL_UNAVAILABLE', 'Select a Linux instance')
    if (guest.status !== 'running' || guest.isFrozen || guest.trafficOperationLocked) throw new VirtError('INSTANCE_NOT_RUNNING', 'Start or unlock the instance before connecting')
    let path
    if (protocol === 'ssh' && guest.username?.trim()) path = route + '/ssh'
    else if (['exec', 'serial', 'attach', 'namespace'].includes(protocol) &&
      (await this.console(id, signal)).capabilities.some(item => item.protocol === protocol && item.terminal && item.available)) {
      path = route + '/console/terminal/ws?protocol=' + protocol
    } else throw new VirtError('TERMINAL_UNAVAILABLE', 'The selected terminal is not available')
    if (!session || this.closed || revision !== this.revision || session.id !== this.session?.id || signal?.aborted) throw new VirtError('SESSION_CHANGED', 'Sign in again')
    if (this.terminals.size >= 4) throw new VirtError('TERMINAL_LIMIT', 'Close an unused terminal first')
    const url = new URL(this.session.baseUrl + '/api/v1' + path)
    url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:'
    const socket = new WebSocket(url, { headers: { Authorization: 'Bearer ' + this.session.token } })
    socket.binaryType = 'arraybuffer'
    const key = randomUUID()
    const entry = { id, revision, socket, chunks: [], size: 0, wake: null, ended: false, checked: Date.now() }
    const end = () => {
      entry.ended = true
      entry.wake?.()
    }
    const close = () => {
      if (!this.terminals.delete(key)) return
      clearTimeout(entry.timer)
      end()
      socket.close()
    }
    entry.close = close
    entry.touch = () => {
      clearTimeout(entry.timer)
      // A closed window or an interrupted bridge may never send terminal_close.
      entry.timer = setTimeout(close, 45000)
      entry.timer.unref()
    }
    this.terminals.set(key, entry)
    entry.touch()
    socket.onmessage = ({ data }) => {
      if (entry.ended) return
      const chunk = Buffer.from(data)
      if (!chunk.length) return
      if (entry.size + chunk.length > 2 * 1024 * 1024 || entry.chunks.length >= 8192) return close()
      entry.chunks.push(chunk)
      entry.size += chunk.length
      entry.wake?.()
    }
    socket.onclose = socket.onerror = end
    try {
      await new Promise((resolve, reject) => {
        const failed = () => reject(new VirtError('TERMINAL_CONNECT', 'Check console permissions and WebSocket forwarding', 502))
        const timeout = setTimeout(failed, 20000)
        entry.wake = () => { if (entry.ended) failed() }
        socket.onopen = () => { clearTimeout(timeout); resolve() }
        signal?.addEventListener('abort', close, { once: true })
        entry.cleanup = () => { clearTimeout(timeout); signal?.removeEventListener('abort', close); entry.wake = null }
      })
      if (signal?.aborted || this.terminals.get(key) !== entry || revision !== this.revision) throw new VirtError('TERMINAL_CLOSED', 'Terminal disconnected')
      return { terminal: key }
    } catch (error) {
      close()
      throw error
    } finally { entry.cleanup() }
  }
  async terminal(input, signal) {
    const entry = this.terminals.get(input.terminal)
    const unavailable = () => new VirtError('TERMINAL_CLOSED', 'Terminal disconnected')
    if (!entry || entry.id !== input.instance_id || entry.revision !== this.revision || !this.session) throw unavailable()
    if (input.action === 'terminal_close') { entry.close(); return {} }
    signal?.throwIfAborted()
    // Long-lived WebSockets outlast the HTTP handshake. Check for deletion,
    // lock, expiry or a changed device grant even when only polling for data.
    if (Date.now() - entry.checked >= 30000) {
      entry.checking ??= this.call('get_instance_detail', { instance_id: entry.id }).then(guest => {
        if (guest?.id !== entry.id || !isLinuxGuest(guest) || guest.status !== 'running' || guest.isFrozen || guest.trafficOperationLocked) throw unavailable()
        entry.checked = Date.now()
      }).finally(() => { entry.checking = null })
      try { await entry.checking } catch (error) { entry.close(); throw error }
      signal?.throwIfAborted()
      if (this.terminals.get(input.terminal) !== entry || entry.revision !== this.revision) throw unavailable()
    }
    const { socket } = entry
    entry.touch()
    if (input.action === 'terminal_read') {
      if (entry.wake) throw new VirtError('TERMINAL_BUSY', 'A terminal read is already pending')
      if (!entry.size && !entry.ended) {
        await new Promise(resolve => {
          const timer = setTimeout(resolve, 15000)
          entry.wake = () => { clearTimeout(timer); resolve() }
          signal?.addEventListener('abort', entry.wake, { once: true })
        })
        signal?.removeEventListener('abort', entry.wake)
        entry.wake = null
      }
      signal?.throwIfAborted()
      if (this.terminals.get(input.terminal) !== entry || entry.revision !== this.revision) throw unavailable()
      const data = Buffer.concat(entry.chunks, entry.size).toString('base64')
      entry.chunks = []; entry.size = 0
      if (entry.ended) entry.close()
      else if (!data) socket.send('{"type":"ping"}')
      return { data, closed: entry.ended }
    }
    if (entry.ended) throw unavailable()
    if (socket.bufferedAmount > 256 * 1024) { entry.close(); throw unavailable() }
    if (input.action === 'terminal_resize') {
      const { cols, rows } = input
      if (![cols, rows].every(n => Number.isInteger(n) && n > 0 && n <= 1000)) throw new VirtError('INVALID_ARGUMENTS', 'Invalid terminal dimensions')
      socket.send(JSON.stringify({ type: 'resize', cols, rows }))
    } else if (input.action === 'terminal_input' && typeof input.data === 'string' && input.data.length <= 16384) {
      // Binary frames preserve UTF-8 and cannot be confused with resize/ping JSON.
      socket.send(Buffer.from(input.data))
    } else throw new VirtError('INVALID_ARGUMENTS', 'Invalid terminal input')
    return {}
  }
  closeTerminals(instance) {
    for (const entry of this.terminals.values()) if (instance == null || entry.id === instance) entry.close()
  }
  async sshTarget(instance, signal) {
    const area = this.admin ? 'admin' : 'user'
    const detail = await this.request('/' + area + '/instances/' + instance, 'GET', undefined, signal, false, { raw: true })
    if (detail?.id !== instance) throw new VirtError('INVALID_RESPONSE', 'The instance identity could not be verified')
    if (detail.status !== 'running' || detail.isFrozen || detail.trafficOperationLocked) throw new VirtError('INSTANCE_NOT_RUNNING', 'Start or unlock the instance before connecting')
    const str = value => typeof value === 'string' ? value.trim() : ''
    const username = str(detail.username)
    if (!username) throw new VirtError('SSH_USERNAME_MISSING', 'Configure an SSH login on the instance before connecting')
    let host = str(detail.sshHost) || str(detail.publicIP) || str(detail.publicIPv6)
    let port = Number(detail.sshPort ?? 22)
    if (!host && !detail.networkType) throw new VirtError('SSH_ADDRESS_MISSING', 'No SSH address is available for this instance')
    const shared = !detail.networkType || ['nat_ipv4', 'nat_ipv4_ipv6', 'no_port_mapping'].includes(detail.networkType)
    if (detail.networkType === 'ipv6_only') host = str(detail.sshHost) || str(detail.publicIPv6) || str(detail.ipv6Address)
    // PublicIP can be a provider fallback. Never send a guest password to
    // a shared host until its live SSH forwarding record has been verified.
    if (!str(detail.sshHost) && (shared || detail.hasSshMapping === true)) {
      const ports = await this.call('list_ports', { instance_id: instance }, signal)
      const mappings = ports.list.filter(row => (row.isSSH || row.isSsh) && row.status === 'active' &&
        ['tcp', 'both'].includes(row.protocol) && (row.instanceId == null || row.instanceId === instance))
      const matching = mappings.filter(row => row.hostPort === port)
      const mapping = mappings.length === 1 ? mappings[0] : matching.length === 1 ? matching[0] : null
      if (!mapping) throw new VirtError('SSH_MAPPING_MISSING', 'No unambiguous active TCP SSH mapping was found for this instance')
      port = mapping.hostPort
      host = mapping.mappingType === 'controller' ? new URL(this.session.baseUrl).hostname : str(ports.publicIP) || str(detail.publicIP)
    }
    host = host.replace(/^\[([a-fA-F\d:]+)\]$/, '$1')
    if (!host) throw new VirtError('SSH_ADDRESS_MISSING', 'No SSH address is available for this instance')
    if ((!isIP(host) && !/^(?=.{1,253}$)[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?$/i.test(host)) || !/^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$/.test(username)) throw new VirtError('SSH_TARGET_INVALID', 'Check the instance SSH host and username')
    if (!Number.isInteger(port) || port < 1 || port > 65535) throw new VirtError('SSH_PORT_INVALID', 'Check the instance SSH port')
    const key = createHash('sha256').update(this.session.baseUrl + '/' + this.session.user.id).digest('hex').slice(0, 10)
    const machineId = 'ocv-' + key + '-' + instance
    const name = 'OneClickVirt · ' + (str(detail.alias) || str(detail.name) || 'Instance').replace(/[\u0000-\u001f\u007f]/g, ' ').slice(0, 128) + ' · #' + instance
    return { machineId, name, host, port, username, linux: isLinuxGuest(detail), password: typeof detail.password === 'string' ? detail.password : '' }
  }
  async withRemote(instanceId, signal, work) {
    const session = await this.restore(signal), revision = this.revision
    if (!session) throw new VirtError('LOGIN_REQUIRED', 'Sign in before connecting', 401)
    const instance = positive(instanceId, 'instance_id')
    if (this.connecting.has(instance)) throw new VirtError('REMOTE_BUSY', 'A connection to this instance is already being prepared')
    this.connecting.add(instance)
    const check = async () => {
      const changed = session.persistent && !matching(await this.store.read(), this.session)
      if (signal?.aborted || changed || this.closed || this.pending || revision !== this.revision || session.id !== this.session?.id) throw new VirtError('SESSION_CHANGED', 'Session changed or connection cancelled')
    }
    try {
      await check()
      const target = await this.sshTarget(instance, signal)
      await check()
      return await work(target, check)
    } finally { this.connecting.delete(instance) }
  }
  directory(remotePath) {
    if (typeof remotePath !== 'string' || remotePath.length > 1024 || /[\u0000-\u001f\u007f]/.test(remotePath) || !/^(?:\/|[a-zA-Z]:[\\/])/.test(remotePath.trim())) throw new VirtError('INVALID_ARGUMENTS', 'Enter an existing absolute POSIX or Windows directory')
    return remotePath.trim()
  }
  async prepareRemoteWorkspace(instanceId, remotePath, signal, usePassword = false) {
    const remote = this.dshRemote
    if (!remote) throw new VirtError('REMOTE_UNAVAILABLE', 'Install and enable dsh-remote to create a remote workspace')
    remotePath = this.directory(remotePath)
    return this.withRemote(instanceId, signal, async ({ machineId, name, host, port, username, password }, check) => {
      const verify = async () => {
        await check()
        if (this.dshRemote !== remote) throw new VirtError('REMOTE_UNAVAILABLE', 'DSH Remote was unloaded')
      }
      const secure = machine => machine?.passwordSet === true && ['secret', 'windows', 'keychain'].includes(machine.credentialBackend)
      let created = false
      try {
        const { machines } = await remote.listMachines()
        if (!Array.isArray(machines)) throw new VirtError('REMOTE_INCOMPATIBLE', 'Cannot read DSH Remote machine records')
        const existing = machines.find(machine => machine?.id === machineId)
        await verify()
        if (existing) {
          if (existing.passwordSet && !secure(existing)) throw new VirtError('REMOTE_CREDENTIALS_INSECURE', 'Check secure storage for the existing DSH Remote entry')
          if (existing.host !== host || Number(existing.port) !== port || existing.username !== username || existing.useSshConfig || existing.proxy?.host || existing.hostKeyMode === 'off' || (secure(existing) && existing.hostKeyMode !== 'verify') || (!secure(existing) && !existing.useAgent && !existing.privateKeyPath)) throw new VirtError('REMOTE_TARGET_CHANGED', 'Check the existing DSH Remote machine, endpoint and login before retrying')
        } else {
          if (usePassword && (!password || password === '[redacted]')) throw new VirtError('SSH_PASSWORD_MISSING', 'This instance did not provide an SSH password. Use an SSH agent instead.')
          const savePassword = usePassword
          // dsh-remote writes a Host block keyed by address. Never replace
          // a different guest's NAT mapping, or send passwords on first use.
          if (machines.some(item => item?.host === host && (Number(item.port) !== port || item.username !== username))) throw new VirtError('REMOTE_TARGET_CHANGED', 'Another DSH Remote machine uses this SSH address. Use native DSH instead.')
          const patch = { id: machineId, name, host, port, username, hostKeyMode: savePassword ? 'verify' : 'accept-new', ...(savePassword ? { password, encryptPassword: true } : { useAgent: true }) }
          const saved = await remote.upsertMachine(patch)
          created = saved?.machine?.id === machineId
          if (!created) throw new VirtError('REMOTE_MACHINE_SAVE_FAILED', 'DSH Remote did not confirm the saved machine')
          if (saved.warnings?.some(value => /ssh[/\\]config/i.test(value))) throw new VirtError('REMOTE_TARGET_CHANGED', 'Check the existing SSH configuration before continuing')
          if (savePassword && (!secure(saved.machine) || saved.warnings?.some(value => /secret-store-(?:refused|failed)/i.test(value)))) {
            throw new VirtError('REMOTE_CREDENTIAL_STORE_FAILED', 'Enable OS secure credential storage or use SSH agent authentication')
          }
          if (savePassword && saved.machine.hostKeyMode !== 'verify') throw new VirtError('REMOTE_HOSTKEY', 'Verify SSH host keys before sending an instance password')
          await verify()
        }
        const result = await remote.pickRemoteWorkspace({ machineId, remotePath: remotePath.trim(), registerWorkspace: true })
        await verify()
        if (!result || result.machineId && result.machineId !== machineId) throw new VirtError('REMOTE_WORKSPACE_FAILED', 'DSH Remote did not confirm this machine')
        let workspace = result.workspace
        if (!workspace?.id && result.localMirror && this.resolveWorkspace) {
          try { workspace = await this.resolveWorkspace(result.localMirror) } catch {}
          await verify()
        }
        const title = String(workspace?.title || result.title || name)
        return redact({
          mode: 'remote', instanceId, machineId, machineName: name, remotePath: result.remotePath || remotePath.trim(), title,
          workspace: workspace?.id ? { id: String(workspace.id), title } : null,
          workspaceRegistered: Boolean(workspace?.id), currentMachineChanged: false, currentChatChanged: false,
        }, [password, this.session.token])
      } catch (error) {
        if (created) {
          try { await remote.removeMachine(machineId) }
          catch { throw new VirtError('REMOTE_CLEANUP_FAILED', 'Check DSH Remote and remove the newly created machine ' + machineId) }
        }
        if (error instanceof VirtError) throw error
        const hints = {
          AUTH: 'SSH authentication failed. Check the key or stored password in DSH Remote.',
          CREDENTIALS: 'Unlock the credential store or use SSH agent authentication.',
          HOSTKEY: 'Verify the host fingerprint in DSH Remote before reconnecting.',
          NETWORK: 'Check SSH access from this DSH host and the mapped port.',
          TIMEOUT: 'SSH timed out. Check the firewall and mapped port.',
          NOT_A_DIRECTORY: 'Choose an existing directory readable by the SSH user.',
          SFTP: 'Check that the guest permits SFTP and directory access.',
        }
        const code = Object.hasOwn(hints, error?.code) ? error.code : null
        throw new VirtError(code ? 'REMOTE_' + code : 'REMOTE_WORKSPACE_FAILED', hints[code] || 'Check SSH access and the remote directory in DSH Remote', 502)
      }
    })
  }
  async ensureExecHost(instanceId, target, adapter, check) {
    const { machineId, name, host, username, port } = target
    const key = [host, username, port, target.linux].join('/')
    const existing = this.execRegistrations.get(instanceId)
    if (existing && existing.key !== key) throw new VirtError('REMOTE_TARGET_CHANGED', 'Unregister the old execution host before registering a changed SSH target')
    if (existing) return existing
    const close = await adapter.register({ machineId, name, host, username, port, linux: target.linux })
    try {
      await check()
      if (this.execAdapter !== adapter) throw new VirtError('EXEC_UNAVAILABLE', 'The execution host provider was unloaded')
      const registration = { key, close }
      this.execRegistrations.set(instanceId, registration)
      return registration
    } catch (error) { await close(); throw error }
  }
  async registerExecHost(instanceId, signal) {
    const adapter = this.execAdapter
    if (!adapter) throw new VirtError('EXEC_UNAVAILABLE', 'Enable the DSH Execution Host bundle for native OpenSSH')
    return this.withRemote(instanceId, signal, async (target, check) => {
      await this.ensureExecHost(instanceId, target, adapter, check)
      return { instanceId, handle: target.machineId, name: target.name, registered: true, connected: false, currentChatChanged: false }
    })
  }
  async prepareNativeWorkspace(instanceId, remotePath, signal, panel) {
    const adapter = this.execAdapter, native = this.nativeWorkspace
    if (!this.nativeAvailable) throw new VirtError('EXEC_UNAVAILABLE', 'Enable the DSH Execution Host bundle and workspace registry')
    const directory = this.directory(remotePath)
    const timeout = AbortSignal.timeout(120000)
    const active = signal ? AbortSignal.any([signal, timeout]) : timeout
    return this.withRemote(instanceId, active, async (target, check) => {
      const { machineId, name, host, port, username } = target
      const prior = this.execRegistrations.get(instanceId)
      const registration = await this.ensureExecHost(instanceId, target, adapter, check)
      const verify = async () => {
        await check()
        if (this.nativeWorkspace !== native || this.execAdapter !== adapter || this.execRegistrations.get(instanceId) !== registration) throw new VirtError('EXEC_UNAVAILABLE', 'The execution host was disconnected')
      }
      const pending = this.trustChallenges.get(instanceId)
      this.trustChallenges.delete(instanceId)
      let question, completed = false
      try {
        const capabilities = await adapter.connect(machineId, active, async input => {
          await verify()
          if (input.hostname !== host || Number(input.port) !== port || !input.keys?.length) return false
          const keys = input.keys.map(({ type, fingerprint }) => ({ type, fingerprint }))
          if (keys.some(key => !key.type || !key.fingerprint)) return false
          const identity = JSON.stringify([machineId, username, host, port, directory, keys])
          if (pending && panel?.challenge === pending.id && pending.expires > Date.now() && pending.identity === identity) return true
          if (panel) {
            const id = randomUUID()
            this.trustChallenges.set(instanceId, { id, expires: Date.now() + 120000, identity })
            question = { instanceId, host, port, username, keys, challenge: id, workspaceRegistered: false }
          }
          return false
        })
        await verify()
        if (question) return question
        const location = await native.locate(machineId, directory, active)
        await verify()
        if (!location?.path) throw new VirtError('REMOTE_NOT_A_DIRECTORY', 'Check the SSH directory')
        const workspace = await native.register(location.path, name + ' · ' + directory)
        await verify()
        if (!workspace?.id) throw new VirtError('NATIVE_WORKSPACE_FAILED', 'DSH did not register this remote directory')
        completed = true
        return { mode: 'native', instanceId, machineId, title: redact(workspace.title || name, [target.password, this.session.token]), remotePath: directory,
          enforcement: capabilities?.sandbox?.enforcement || 'unknown', workspaceRegistered: true,
          workspace: { id: String(workspace.id) }, currentMachineChanged: false, currentChatChanged: false }
      } catch (error) {
        if (error instanceof VirtError) throw error
        if (active.aborted) throw new VirtError('REMOTE_TIMEOUT', 'The remote workspace request timed out or was cancelled')
        await verify()
        if (question) return question
        if (error.code === 'EXEC_HOST_SSH_HOST_KEY_UNTRUSTED') throw new VirtError('REMOTE_HOSTKEY', 'Verify the SSH fingerprint from the instance panel before connecting')
        if (error.code === 'execHostOption/not-a-directory') throw new VirtError('REMOTE_NOT_A_DIRECTORY', 'Choose an existing directory on the instance')
        if (/permission denied|authentication failed/i.test(error.message)) throw new VirtError('REMOTE_AUTH', 'Verify the local SSH key or SSH agent')
        if (/host key verification|host identification has changed/i.test(error.message)) throw new VirtError('REMOTE_HOSTKEY', 'The SSH host key has changed. Verify it on the instance')
        if (/^EXEC_HOST_SSH_(?:NODE|BOOTSTRAP|DAEMON|DEPENDENCY)/.test(error.code)) throw new VirtError('EXEC_BOOTSTRAP_FAILED', 'DSH could not prepare the runtime. Check Node.js, disk space and network on the guest')
        throw new VirtError('NATIVE_WORKSPACE_FAILED', 'Check SSH connectivity, local keys, remote directory and the DSH execution host runtime')
      } finally {
        if (!prior && !completed && this.execRegistrations.get(instanceId) === registration) {
          this.execRegistrations.delete(instanceId)
          await registration.close()
        }
      }
    })
  }
  async clearExecHosts(instance) {
    if (instance == null) this.trustChallenges.clear()
    else this.trustChallenges.delete(instance)
    for (const [id, registration] of this.execRegistrations) {
      if (instance != null && id !== instance) continue
      this.execRegistrations.delete(id)
      await registration.close()
    }
  }
  dispose() {
    this.closed = true; ++this.revision; this.closeTerminals()
    for (const controller of this.controllers) controller.abort()
    this.session = null
    return this.clearExecHosts()
  }
}
