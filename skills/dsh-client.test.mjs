import test from 'node:test'
import assert from 'node:assert/strict'
import { readFile, mkdtemp, rm } from 'node:fs/promises'
import path from 'node:path'
import os from 'node:os'
import { JSDOM } from 'jsdom'
import React, { act } from 'react'
import { fixture, terminalSockets } from './dsh-fixture.mjs'
import { apply, renderToolOutput } from './dsh-plugin.mjs'
test('native page keeps mounted state across navigation; both roles can create and edit aliases without leaking browser credentials', async t => {
  const backend = await fixture(), directory = await mkdtemp(path.join(os.tmpdir(), 'ocv-client-'))
  const effects = [], slots = new Map(), openBundles = [], remoteCalls = []; let endpoint
  const execAdapter = {
    async register() { return async () => {} },
    async connect(id, signal, confirm) {
      if (!await confirm({ hostname: '203.0.113.7', port: 22007, keys: [{ type: 'ssh-ed25519', fingerprint: 'SHA256:lab' }] })) {
        throw Object.assign(new Error('untrusted'), { code: 'EXEC_HOST_SSH_HOST_KEY_UNTRUSTED' })
      }
      return { sandbox: { enforcement: 'full' } }
    },
  }
  const nativeWorkspace = {
    async locate(id, path) { return { path } },
    async register(path, title) { return { id: 'native-work', title } },
  }
  const dshRemote = {
    apiVersion: 1,
    listMachines: async () => ({ machines: [], currentId: 'existing-remote' }),
    upsertMachine: async patch => { remoteCalls.push({ method: 'upsertMachine', patch }); return { machine: { id: patch.id, hostKeyMode: patch.hostKeyMode, passwordSet: true, credentialBackend: 'keychain' }, warnings: [] } },
    removeMachine: async id => { remoteCalls.push({ method: 'removeMachine', id }) },
    pickRemoteWorkspace: async options => { remoteCalls.push({ method: 'pickRemoteWorkspace', options }); return { title: 'OneClickVirt Web VM', remotePath: options.remotePath, workspace: { id: 'workspace-7', title: 'OneClickVirt Web VM' } } },
  }
  const enabled = [], sockets = terminalSockets(t)
  let injectWorkspace, outcome = 'failed'
  const manager = {
    async setBundleEnabled(name, value) {
      enabled.push([name, value])
      if (outcome === 'applied') injectWorkspace({
        execHostOption: { createWorkspace: nativeWorkspace.locate }, execHostPolicy: {},
        workspaceRegistry: { create: nativeWorkspace.register }, effect: fn => effects.push(fn()),
      })
      return { application: outcome }
    },
  }
  apply({
    get: name => name === 'pluginManager' ? manager : undefined,
    effect: fn => effects.push(fn()),
    inject: (names, fn) => {
      if (names[0] === 'connection') fn({ connection: { fetch: { register: route => { endpoint = route.fetch } } } })
      if (names[0] === 'execHostOption') injectWorkspace = fn
    },
  }, { stateDir: directory, environment: {}, dshRemote, execAdapter })
  const dom = new JSDOM('<div id="root"></div>', { url: 'http://dsh.local', runScripts: 'outside-only', pretendToBeVisual: true }), window = dom.window
  const previous = { window: globalThis.window, document: globalThis.document, act: globalThis.IS_REACT_ACT_ENVIRONMENT }
  globalThis.window = window; globalThis.document = window.document; globalThis.IS_REACT_ACT_ENVIRONMENT = true
  window.HTMLCanvasElement.prototype.getContext = () => null
  window.matchMedia = () => ({ matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {} })
  window.ResizeObserver = class { observe() {} disconnect() {} }
  window.HTMLElement.prototype.getBoundingClientRect = () => ({ top: 0, left: 0, width: 1200, height: 900 })
  // The bridge constructs Node Requests; use its AbortSignal realm as well.
  window.AbortController = globalThis.AbortController; window.AbortSignal = globalThis.AbortSignal
  const { version: installed } = JSON.parse(await readFile(new URL('../package.json', import.meta.url), 'utf8'))
  const [major, minor, patch] = installed.split('.').map(Number)
  const available = [major, minor, patch + 1].join('.')
  const pending = new Set()
  window.fetch = async (url, options) => {
    if (String(url).startsWith('https://registry.npmjs.org/')) return Response.json({ name: 'dsh-plugin-oneclickvirt', version: available })
    const request = endpoint(new Request('http://dsh.local/api/oneclickvirt.plugin', options)); pending.add(request)
    try { return await request } finally { pending.delete(request) }
  }
  let plugin, dict, unmounted = false, lateUpdates = 0
  const observedReact = { ...React, useState(initial) {
    const [value, update] = React.useState(initial)
    return [value, next => { if (unmounted) lateUpdates++; return update(next) }]
  } }
  window.__ModuleLoader__ = { load: module => { plugin = module.factory(() => observedReact) } }
  window.eval(await readFile(new URL('./dsh-client.js', import.meta.url), 'utf8'))
  const uiContext = { get: name => name === 'pluginNavigation' ? { openBundle: name => openBundles.push(name) } : undefined, locale: { register: (_id, values) => { dict = values.en }, bind: () => key => dict[key] || key }, effect: fn => effects.push(fn()), layout: { selectPanel() {} }, slots: { inject: (_name, fn) => { fn(); return () => {} }, register: (config, component) => { slots.set(config.name === 'tool.call.toolview' ? config.key : config.name, component); return () => {} } } }
  plugin.apply(uiContext)
  const { createRoot } = await import('react-dom/client')
  const root = createRoot(window.document.getElementById('root'))
  const render = show => root.render(React.createElement(React.Fragment, null, show && React.createElement(slots.get('main')), React.createElement(slots.get('shell.overlay'), { t: key => dict[key] || key })))
  const settle = async (fn = () => {}) => { await act(async () => { await fn(); await new Promise(resolve => setTimeout(resolve, 70)) }) }
  const waitFor = async predicate => { const deadline = Date.now() + 5000; while (!predicate() && Date.now() < deadline) await settle(); assert(predicate(), window.document.querySelector('.ocv-error')?.textContent || 'page did not settle') }
  const elements = label => [...window.document.querySelectorAll('button')].filter(node => node.textContent === label)
  const click = label => { const node = elements(label)[0]; assert(node, 'button: ' + label); assert(!node.disabled, 'enabled: ' + label); node.click() }
  const openTab = async label => {
    const target = elements(label).find(node => node.getAttribute('role') === 'tab')
    assert(target && !target.disabled, 'available tab: ' + label)
    await settle(() => target.click())
    assert.deepEqual([...window.document.querySelectorAll('[role="tab"][aria-selected="true"]')].map(node => node.textContent), [label])
    assert.equal(window.document.getElementById(target.getAttribute('aria-controls')).getAttribute('aria-labelledby'), target.id)
  }
  const change = (input, value) => {
    assert(input)
    const prototype = input.tagName === 'SELECT' ? window.HTMLSelectElement.prototype : window.HTMLInputElement.prototype
    Object.getOwnPropertyDescriptor(prototype, 'value').set.call(input, value)
    input.dispatchEvent(new window.Event(input.tagName === 'SELECT' ? 'change' : 'input', { bubbles: true }))
    input.dispatchEvent(new window.Event('change', { bubbles: true }))
  }
  const named = label => [...window.document.querySelectorAll('label')].find(node => node.firstChild?.textContent === label)?.querySelector('input,select')
  t.after(async () => { if (!unmounted) await act(() => root.unmount()); for (const effect of effects.reverse()) await effect?.(); await Promise.allSettled([...pending]); window.close(); Object.assign(globalThis, { window: previous.window, document: previous.document, IS_REACT_ACT_ENVIRONMENT: previous.act }); await backend.close(); await rm(directory, { recursive: true, force: true }) })
  await settle(() => render(true))
  await waitFor(() => window.document.querySelector('[data-oneclickvirt-install-guide]'))
  await waitFor(() => window.document.querySelector('[data-plugin-update]'))
  assert.match(window.document.querySelector('[data-oneclickvirt-install-guide]').textContent, /must be installed and running/i)
  assert.equal(window.document.querySelectorAll('[data-oneclickvirt-install-guide] a').length, 0, 'the controller notice keeps links in the project tab')
  await settle(() => change(named('Username'), 'draft-user'))
  await openTab('Plugin settings')
  assert(!named('Deployment URL'), 'settings must not render the sign-in form')
  assert(!window.document.querySelector('[data-oneclickvirt-install-guide]'))
  assert(!window.document.querySelector('[data-oneclickvirt-about]'))
  const settingsToggle = () => window.document.querySelector('[data-oneclickvirt-settings] input[type=checkbox]')
  assert(settingsToggle().checked)
  await settle(() => settingsToggle().click())
  await openTab('About this project')
  assert(!settingsToggle())
  assert(!named('Deployment URL'), 'about must not render the sign-in form')
  assert(!window.document.querySelector('[data-oneclickvirt-install-guide]'))
  const about = window.document.querySelector('[data-oneclickvirt-about]')
  assert.equal(about.querySelector('a[href="https://www.spiritlhl.net/guide/oneclickvirt/oneclickvirt_install.html"]')?.textContent, 'Basic installation')
  assert.equal(about.querySelector('a[href="https://www.spiritlhl.net/guide/oneclickvirt/oneclickvirt_advanced_install.html"]')?.textContent, 'Advanced installation')
  assert.equal(about.querySelector('a[href="https://github.com/oneclickvirt/oneclickvirt"]')?.textContent, 'GitHub repository')
  assert.equal(about.querySelector('a[href="https://cnb.cool/oneclickvirt/oneclickvirt"]')?.textContent, 'CNB mirror')
  assert(window.document.querySelector('[data-plugin-update]').textContent.includes(`Current version ${installed}, latest version ${available}.`))
  click('View update in DSH Plugin Manager')
  assert.deepEqual(openBundles, ['dsh-plugin-oneclickvirt'])
  await openTab('Plugin settings')
  assert(!settingsToggle().checked)
  assert(!window.document.querySelector('[data-oneclickvirt-about]'))
  await settle(() => window.document.querySelector('[role="tab"][aria-selected="true"]').dispatchEvent(new window.KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true })))
  assert.equal(window.document.activeElement.textContent, 'About this project')
  assert(window.document.querySelector('[data-oneclickvirt-about]'))
  await openTab('Sign in')
  assert.equal(named('Username').value, 'draft-user')
  assert(!window.localStorage.getItem('oneclickvirt.dsh.ui.v1').includes('draft-user'))
  assert(!settingsToggle())
  assert(window.document.querySelector('[data-oneclickvirt-install-guide]'))
  for (const role of ['admin', 'user']) {
    await settle(() => { change(named('Deployment URL'), backend.baseUrl); change(named('Username'), role); change(named('Password'), 'fixture-password') })
    await settle(() => window.document.querySelector('form').dispatchEvent(new window.Event('submit', { bubbles: true, cancelable: true })))
    await waitFor(() => window.document.body.textContent.includes(role + ' · ' + role) || window.document.querySelector('.ocv-error'))
    assert(window.document.body.textContent.includes(role + ' · ' + role), window.document.querySelector('.ocv-error')?.textContent || 'login not completed')
    const dashboardMetric = role === 'admin' ? 'CPU usage' : 'Used quota'
    await waitFor(() => window.document.body.textContent.includes(dashboardMetric))
    assert.equal(window.document.querySelector('.ocv-error'), null, 'overview request must validate')
    assert(window.document.querySelector('.ocv-overview-grid').textContent.includes(dashboardMetric), 'overview loaded as labeled metrics')
    assert(window.document.querySelector('.ocv-overview-grid').textContent.includes(role === 'admin' ? '12.56%' : 'Snapshot slots'))
    if (role === 'admin') assert(window.document.querySelector('.ocv-overview-grid').textContent.includes('23m 58s'), 'controller uptime is concise and keeps its field aligned')
    assert(!window.document.querySelector('.ocv-raw[open]'))
    await settle(() => click('Check health'))
    await waitFor(() => window.document.querySelector('section[aria-label="Details"]'))
    await openTab('Plugin settings')
    assert(settingsToggle())
    assert(!window.document.querySelector('section[aria-label="Details"]'))
    assert(!window.document.body.textContent.includes('CPU usage'))
    await openTab('About this project')
    assert(!settingsToggle())
    assert(window.document.querySelector('[data-oneclickvirt-about]'))
    assert(!elements('Sign in').length)
    await settle(() => click('Instances'))
    await waitFor(() => window.document.body.textContent.includes('host-original'))
    assert(window.document.body.textContent.includes('host-original'))
    await settle(() => click(backend.state.instances[0].alias || 'host-original'))
    await waitFor(() => window.document.querySelector('section[aria-label="Details"]'))
    assert(window.document.querySelector('.ocv-data-grid'), 'instance detail uses structured fields')
    assert(window.document.querySelector('.ocv-raw') && !window.document.querySelector('.ocv-raw[open]'), 'raw JSON stays collapsed')
    if (role === 'admin') {
      await settle(() => click('Enable Execution Host in DSH'))
      await settle(() => click('Cancel'))
      assert.equal(enabled.length, 0)
      await settle(() => click('Enable Execution Host in DSH'))
      await settle(() => click('Enable host service'))
      await waitFor(() => window.document.querySelector('[role=dialog] [role=alert]')?.textContent.includes('could not enable'))
      outcome = 'restart-required'
      await settle(() => click('Enable host service'))
      await waitFor(() => window.document.body.textContent.includes('Restart DSH'))
      outcome = 'applied'
      await settle(() => click('Enable Execution Host in DSH'))
      await settle(() => click('Enable host service'))
      await waitFor(() => elements('Create native DSH workspace').length)
      assert.deepEqual(enabled, Array(3).fill(['@deepseek-ai/dsh-client-ui-exec-host', true]))
      assert.deepEqual(openBundles, ['dsh-plugin-oneclickvirt'])
    }
    backend.state.custom = ({ route, send }) => {
      if (route.endsWith('/instances/7/console')) {
        send({ capabilities: [{ protocol: 'exec', available: true, terminal: true }, { protocol: 'serial', available: false, terminal: true }] })
        return true
      }
    }
    await settle(() => click('Open console'))
    await waitFor(() => window.document.querySelector('.ocv-tty textarea') && window.document.querySelector('.ocv-tty-toolbar select'))
    const currentSocket = () => sockets.at(-1)
    await waitFor(() => currentSocket()?.sent.length && !currentSocket().closed)
    const first = currentSocket()
    assert.equal(first.url.pathname, '/api/v1/' + role + '/instances/7/ssh')
    const selector = window.document.querySelector('.ocv-tty-toolbar select')
    assert.deepEqual([...selector.options].map(item => item.value), ['ssh', 'exec'])
    const terminal = window.document.querySelector('.ocv-tty textarea')
    assert.equal(window.document.activeElement, terminal)
    await settle(() => terminal.dispatchEvent(new window.KeyboardEvent('keydown', { key: 'Escape', keyCode: 27, bubbles: true })))
    assert(window.document.querySelector('.ocv-tty'), 'Escape belongs to the terminal')
    await waitFor(() => first.sent.some(data => Buffer.isBuffer(data) && data.toString() === '\x1b'))
    await settle(() => change(selector, 'exec'))
    await waitFor(() => first.closed && currentSocket() !== first)
    const second = currentSocket()
    assert.equal(second.url.search, '?protocol=exec')
    await settle(() => click('Reconnect'))
    await waitFor(() => second.closed && currentSocket() !== second)
    await settle(() => window.document.querySelector('.ocv-console-modal button').click())
    await waitFor(() => currentSocket().closed)
    backend.state.custom = null
    // Existing viewer-only guests still use the same short-lived web ticket.
    backend.state.detail = { ...backend.state.instances[0], osType: 'android' }
    await settle(() => click(backend.state.instances[0].alias || 'host-original'))
    await waitFor(() => {
      const consoleAction = elements('Open console')[0]
      return consoleAction && !consoleAction.disabled
    })
    await settle(() => click('Open console'))
    await waitFor(() => window.document.querySelector('.ocv-console-frame'))
    const frame = window.document.querySelector('.ocv-console-frame')
    assert.match(frame.src, /\/api\/v1\/(admin|user)\/instances\/7\/console\/web\/test-ticket\/$/)
    assert(!window.document.body.textContent.includes('test-ticket'), 'console ticket is absent from visible chat or page text')
    await settle(() => window.document.querySelector('.ocv-console-modal button').click())
    backend.state.detail = null
    await settle(() => click(backend.state.instances[0].alias || 'host-original'))
    await settle(() => click('Create native DSH workspace'))
    await settle(() => click('Create remote workspace'))
    await waitFor(() => window.document.querySelector('[role="dialog"]')?.textContent.includes('SHA256:lab'))
    assert(named('Remote directory').disabled, 'the directory cannot change during fingerprint verification')
    await settle(() => click('Fingerprint verified, connect'))
    await waitFor(() => window.document.body.textContent.includes('remote host supports restricted commands'))
    assert(!window.document.querySelector('[role="dialog"]'))
    assert(elements('Prepare DSH Remote workspace').length === 1)
    await settle(() => click('Prepare DSH Remote workspace'))
    assert(window.document.querySelector('[role="dialog"]'))
    assert.match(window.document.querySelector('[role="dialog"]').textContent, /secure credential store/i)
    assert.equal(named('Remote directory').value, '/home/ocv')
    assert.equal(window.document.querySelector('[role="dialog"] input[type="checkbox"]').checked, false)
    await settle(() => window.document.querySelector('[role="dialog"] input[type="checkbox"]').click())
    await settle(() => click('Create remote workspace'))
    await waitFor(() => window.document.body.textContent.includes('current chat was not switched'))
    const remoteSave = remoteCalls.find(call => call.method === 'upsertMachine')
    assert.equal(remoteSave.patch.password, 'guest-password')
    assert.equal(remoteSave.patch.encryptPassword, true)
    assert.equal(remoteCalls.find(call => call.method === 'pickRemoteWorkspace').options.remotePath, '/home/ocv')
    assert(!window.document.body.textContent.includes('guest-password'), 'SSH password never appears in the browser UI')
    await settle(() => click('Port mappings'))
    await waitFor(() => window.document.body.textContent.includes('22007 → 22'))
    await settle(() => click('Snapshots'))
    await waitFor(() => window.document.body.textContent.includes('baseline'))
    await settle(() => click('Create snapshot'))
    assert.equal(named('Snapshot name').value, '')
    await settle(() => change(named('Snapshot name'), 'before-upgrade'))
    await settle(() => click('Confirm operation'))
    await waitFor(() => window.document.body.textContent.includes('Submitted.') && window.document.body.textContent.includes('Create Snapshot'))
    assert.equal(backend.state.requests.filter(row => row.method === 'POST' && row.route.endsWith('/instances/7/snapshots')).at(-1).body.name, 'before-upgrade')
    await settle(() => click('Instances'))
    await waitFor(() => window.document.body.textContent.includes('host-original'))
    await settle(() => click(backend.state.instances[0].alias || 'host-original'))
    await waitFor(() => window.document.querySelector('section[aria-label="Details"]'))
    await settle(() => click('Snapshots'))
    await waitFor(() => window.document.body.textContent.includes('before-upgrade'))
    await settle(() => elements('Display alias')[0].click())
    await settle(() => change(window.document.querySelector('[role="dialog"] input'), 'New alias'))
    await settle(() => click('Confirm operation'))
    await waitFor(() => backend.state.instances[0].alias === 'New alias' && !elements('Sign out')[0].disabled)
    assert.equal(backend.state.instances[0].alias, 'New alias')
    await settle(() => click('Nodes'))
    await waitFor(() => window.document.body.textContent.includes('Mobile'))
    assert(window.document.querySelector('.ocv-table table'), 'nodes render in a table')
    await settle(() => click('Details'))
    await waitFor(() => window.document.querySelector('section[aria-label="Details"]'))
    assert(window.document.querySelector('.ocv-data-grid'), 'node detail uses labeled fields')
    assert.equal(window.document.querySelector('.ocv-raw[open]'), null)
    if (role === 'admin') {
      assert.match(window.document.querySelector('.ocv-data-grid').textContent, /Node memory \(MB\)/)
      await settle(() => click('Check health'))
      await waitFor(() => window.document.body.textContent.includes('Healthy'))
      assert.equal(window.document.querySelector('.ocv-error'), null)
      await settle(() => click('Monitoring'))
      await waitFor(() => window.document.querySelector('.ocv-data-grid')?.textContent.includes('Healthy'))
    }
    await settle(() => click('Tasks'))
    await waitFor(() => window.document.body.textContent.includes('Installer started. Open the console to finish setup.'))
    assert(window.document.querySelector('.ocv-table table'))
    assert(!window.document.querySelector('pre'), 'no task JSON')
    await settle(() => elements('Details').at(-1).click())
    await waitFor(() => window.document.querySelector('.ocv-steps')?.textContent.includes('Preparing disk'))
    assert.doesNotMatch(window.document.body.textContent, /private output|private command|taskData/)
    await settle(() => click('Close'))
    const panel = window.document.querySelector('.ocv')
    await settle(() => render(false)); assert.equal(window.document.querySelector('[data-oneclickvirt-keeper]').hidden, true)
    await settle(() => render(true)); assert.equal(window.document.querySelector('.ocv'), panel)
    assert.equal(window.document.querySelector('[role="tab"][aria-selected="true"]').textContent, 'Tasks')
    await settle(() => click('Create instance'))
    await settle(() => change(named('Node'), '3'))
    for (let attempt = 0; attempt < 30 && named('Image').disabled; attempt++) await settle()
    assert([...named('Image').options].some(option => option.value === '9'), named('Image').outerHTML + ' error=' + window.document.querySelector('.ocv-error')?.textContent)
    assert.match(named('Image').querySelector('option[value="10"]').textContent, /Requires cgroup v1/)
    await settle(() => change(named('Image'), '10'))
    assert.match(window.document.querySelector('.ocv [role="note"]').textContent, /cgroup v2-only/)
    assert.equal(window.document.querySelector('[data-image-timeouts]').textContent, 'Image time limits in seconds · Initialization 360')
    await settle(() => change(named('Image'), '9'))
    assert.equal(window.document.querySelector('[data-image-timeouts]'), null)
    const imageMinimums = [...window.document.querySelectorAll('[data-image-minimum]')]
    assert.equal(imageMinimums.length, 1)
    assert.equal(imageMinimums[0].getAttribute('data-image-minimum'), 'memory')
    assert.match(imageMinimums[0].textContent, /512 MB/)
    assert.equal(named('Image').value, '9', 'selected image')
    if (role === 'user') await settle(() => { for (const [label, value] of [['CPU cores', 'cpu-1'], ['Memory specification', 'memory-1'], ['Disk specification', 'disk-1'], ['Bandwidth (Mbps)', 'bandwidth-1']]) change(named(label), value) })
    await settle(() => { const form = named('Image').closest('form'); form.dispatchEvent(new window.Event('submit', { bubbles: true, cancelable: true })) })
    const review = window.document.querySelector('[role="dialog"]')
    assert.match(review.textContent, /debian-12/)
    assert.doesNotMatch(review.textContent, /cpu-1|memory-1|disk-1/)
    await settle(() => click('Confirm operation'))
    await waitFor(() => window.document.body.textContent.includes('Submitted.') || window.document.querySelector('.ocv-error'))
    assert(window.document.body.textContent.includes('Submitted.'), window.document.querySelector('.ocv-error')?.textContent || JSON.stringify(backend.state.requests.at(-1)))
    assert.equal(window.document.querySelector('[role="tab"][aria-selected="true"]').textContent, 'Tasks')
    await waitFor(() => window.document.body.textContent.includes('Installer started. Open the console to finish setup.'))
    await settle(() => click('Create instance'))
    await settle(() => change(named('Node'), '4'))
    assert.equal(named('Instance type').value, 'container')
    for (let attempt = 0; attempt < 30 && named('Image').disabled; attempt++) await settle()
    assert([...named('Image').options].some(option => option.value === '11'), named('Image').outerHTML)
    assert.match(named('Image').querySelector('option[value="12"]').textContent, /No display in tests/)
    await settle(() => change(named('Image'), '12'))
    assert.match(window.document.querySelector('.ocv [role="note"]').textContent, /iDroid v0\.8 or later/)
    await settle(() => change(named('Image'), '11'))
    assert.doesNotMatch(window.document.querySelector('.ocv form').textContent, /produced no display/)
    assert.match(window.document.body.textContent, /8192 MB.*40960 MB/)
    const createButton = () => [...window.document.querySelectorAll('.ocv form button[type="submit"]')].at(-1)
    assert.equal(createButton().disabled, true, 'iDroid must not submit below its resource minimum')
    await settle(() => click('Use image minimums'))
    if (role === 'admin') {
      assert.equal(named('Memory (MB)').value, '8192')
      assert.equal(named('Disk (GB)').value, '40')
    } else {
      assert.equal(named('Memory specification').value, 'memory-8gb')
      assert.equal(named('Disk specification').value, 'disk-40gb')
      await settle(() => { change(named('CPU cores'), 'cpu-1'); change(named('Bandwidth (Mbps)'), 'bandwidth-1') })
    }
    assert.equal(createButton().disabled, false, 'iDroid submission becomes available at its minimum')
    await settle(() => createButton().click())
    assert.match(window.document.querySelector('[role="dialog"]').textContent, /iDroid ARM64/)
    await settle(() => click('Cancel'))
    assert.equal(named('Image').value, '11')
    await settle(() => createButton().click())
    await settle(() => click('Confirm operation'))
    await waitFor(() => window.document.body.textContent.includes('Submitted.') || window.document.querySelector('.ocv-error'))
    assert(window.document.body.textContent.includes('Submitted.'), window.document.querySelector('.ocv-error')?.textContent)
    const mobileCreate = backend.state.requests.filter(request => request.method === 'POST' && request.route === '/' + role + '/instances').at(-1)
    assert.equal(role === 'admin' ? mobileCreate.body.provider_id : mobileCreate.body.providerId, 4)
    if (role === 'admin') { assert.equal(mobileCreate.body.instance_type, 'container'); assert.equal(mobileCreate.body.image, 'idroid-arm64'); assert.equal(mobileCreate.body.memory, 8192); assert.equal(mobileCreate.body.disk, 40) }
    else { assert.equal(mobileCreate.body.imageId, 11); assert.equal(mobileCreate.body.memoryId, 'memory-8gb'); assert.equal(mobileCreate.body.diskId, 'disk-40gb') }
    const container = window.document.createElement('div')
    window.document.body.append(container)
    const tool = createRoot(container)
    const showTool = (key, text, labels = dict) => settle(() => tool.render(React.createElement(slots.get('oneclickvirt_' + key), {
      toolName: 'oneclickvirt_' + key, phase: 'result', t: key => labels[key] || key,
      block: { call: { argsRaw: '{"instance_id":7}' }, content: [{ type: 'text', text }] },
    })))
    await showTool('tasks', 'Tasks: 1\n• #31 · running · step.getInstanceInfo')
    assert.match(container.textContent, /Tasks · 1/)
    assert.doesNotMatch(container.textContent, /step\.getInstanceInfo/)
    const zh = JSON.parse(await readFile(new URL('./zh.json', import.meta.url), 'utf8'))
    await showTool('register_exec_host', renderToolOutput('register_exec_host', { name: '研发环境 · #7', handle: 'ocv-test-7' }), zh)
    assert.match(container.textContent, /研发环境 · #7 .*ocv-test-7.*核对 SSH 指纹.*当前对话未切换/)
    assert.doesNotMatch(container.textContent, /Registered|Select the host/)
    await showTool('unregister_exec_host', renderToolOutput('unregister_exec_host', { instanceId: 7 }), zh)
    assert.match(container.textContent, /执行主机已断开。 · #7/)
    assert.doesNotMatch(container.textContent, /Disconnected execution host/)
    await showTool('list_ports', JSON.stringify({list: [{id: 7, name: 'demo', password: 'must-not-leak', webURL: 'private-ticket'}]}))
    await settle(() => container.querySelector('button').click())
    assert.match(container.textContent, /demo/)
    assert.doesNotMatch(container.textContent, /must-not-leak|private-ticket|\{"list"/)
    assert.match(container.textContent, /Instances #7/)
    await settle(() => container.querySelector('section > div button').click())
    await waitFor(() => window.document.querySelector('section[aria-label="Details"]')?.textContent.includes('host-original'))
    await settle(() => tool.unmount())
    container.remove()
    const stored = window.localStorage.getItem('oneclickvirt.dsh.ui.v1')
    assert(!/fixture-password|device-token|test-admin-token|test-user-token/.test(stored))
    await openTab('Plugin settings')
    await settle(() => click('Sign out'))
    await waitFor(() => named('Username') && !window.document.querySelector('form button[type="submit"]').disabled)
    assert.equal(window.document.querySelector('[role="tab"][aria-selected="true"]').textContent, 'Sign in')
    assert(!settingsToggle())
    assert(!window.document.body.textContent.includes('host-original'))
    assert.equal(window.document.querySelector('.ocv-error'), null, 'sign-out must not show a background polling error')
  }

  // The DSH bridge may resolve after the host has disposed the root. Keep the
  // response pending until cleanup so this case does not depend on CI timing.
  const delayed = Promise.withResolvers(), originalFetch = window.fetch
  let signal
  window.fetch = (url, options) => {
    if (JSON.parse(options.body || '{}').action !== 'captcha') return originalFetch(url, options)
    signal = options.signal
    return delayed.promise
  }
  await act(() => click('Load / refresh captcha'))
  assert.equal(signal.aborted, false)
  await act(() => root.unmount())
  unmounted = true
  assert.equal(signal.aborted, true)
  delayed.resolve(Response.json({ data: { image: 'ignored', captchaId: 'late' } }))
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(lateUpdates, 0, 'late bridge responses must not update a disposed React root')
})
