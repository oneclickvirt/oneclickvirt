import test from 'node:test'
import assert from 'node:assert/strict'
import { readFile, mkdtemp, rm } from 'node:fs/promises'
import path from 'node:path'
import os from 'node:os'
import { JSDOM } from 'jsdom'
import React, { act } from 'react'
import { fixture } from './dsh-fixture.mjs'
import { apply } from './dsh-plugin.mjs'
test('native page keeps mounted state across navigation; both roles can create and edit aliases without leaking browser credentials', async t => {
  const backend = await fixture(), directory = await mkdtemp(path.join(os.tmpdir(), 'ocv-client-'))
  const effects = [], slots = new Map(), openBundles = []; let endpoint
  apply({ effect: fn => effects.push(fn()), inject: (names, fn) => { if (names[0] === 'connection') fn({ connection: { fetch: { register: route => { endpoint = route.fetch } } } }) } }, { stateDir: directory, environment: {} })
  const dom = new JSDOM('<div id="root"></div>', { url: 'http://dsh.local', runScripts: 'outside-only', pretendToBeVisual: true }), window = dom.window
  const previous = { window: globalThis.window, document: globalThis.document, act: globalThis.IS_REACT_ACT_ENVIRONMENT }
  globalThis.window = window; globalThis.document = window.document; globalThis.IS_REACT_ACT_ENVIRONMENT = true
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
  const uiContext = { get: name => name === 'pluginNavigation' ? { openBundle: name => openBundles.push(name) } : undefined, locale: { register: (_id, values) => { dict = values.en }, bind: () => key => dict[key] || key }, effect: fn => effects.push(fn()), layout: { selectPanel() {} }, slots: { inject: (_name, fn) => { fn(); return () => {} }, register: (config, component) => { slots.set(config.name, component); return () => {} } } }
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
    for (let attempt = 0; attempt < 30 && !window.document.body.textContent.includes('cpuUsage') && !window.document.querySelector('.ocv-error'); attempt++) await settle()
    assert.equal(window.document.querySelector('.ocv-error'), null, 'overview request must validate')
    assert(window.document.body.textContent.includes('cpuUsage'), 'overview loaded')
    await settle(() => click('Check health'))
    await waitFor(() => window.document.querySelector('section[aria-label="Details"]'))
    await openTab('Plugin settings')
    assert(settingsToggle())
    assert(!window.document.querySelector('section[aria-label="Details"]'))
    assert(!window.document.body.textContent.includes('cpuUsage'))
    await openTab('About this project')
    assert(!settingsToggle())
    assert(window.document.querySelector('[data-oneclickvirt-about]'))
    assert(!elements('Sign in').length)
    await settle(() => click('Instances'))
    await waitFor(() => window.document.body.textContent.includes('host-original'))
    assert(window.document.body.textContent.includes('host-original'))
    await settle(() => elements('Display alias')[0].click())
    await settle(() => change(window.document.querySelector('[role="dialog"] input'), 'New alias'))
    await settle(() => click('Confirm operation'))
    await waitFor(() => backend.state.instances[0].alias === 'New alias' && !elements('Sign out')[0].disabled)
    assert.equal(backend.state.instances[0].alias, 'New alias')
    const panel = window.document.querySelector('.ocv')
    await settle(() => render(false)); assert.equal(window.document.querySelector('[data-oneclickvirt-keeper]').hidden, true)
    await settle(() => render(true)); assert.equal(window.document.querySelector('.ocv'), panel)
    assert.equal(window.document.querySelector('[role="tab"][aria-selected="true"]').textContent, 'Instances')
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
    if (role === 'user') await settle(() => { for (const [label, value] of [['CPU cores', 'cpu-1'], ['Memory (MB)', 'memory-1'], ['Disk (GB)', 'disk-1'], ['Bandwidth (Mbps)', 'bandwidth-1']]) change(named(label), value) })
    await settle(() => { const form = named('Image').closest('form'); form.dispatchEvent(new window.Event('submit', { bubbles: true, cancelable: true })) })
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
    if (role === 'admin') await settle(() => { change(named('Memory (MB)'), '8192'); change(named('Disk (GB)'), '40') })
    else await settle(() => { for (const [label, value] of [['CPU cores', 'cpu-1'], ['Memory (MB)', 'memory-8gb'], ['Disk (GB)', 'disk-40gb'], ['Bandwidth (Mbps)', 'bandwidth-1']]) change(named(label), value) })
    assert.equal(createButton().disabled, false, 'iDroid submission becomes available at its minimum')
    await settle(() => createButton().closest('form').dispatchEvent(new window.Event('submit', { bubbles: true, cancelable: true })))
    await waitFor(() => window.document.body.textContent.includes('Submitted.') || window.document.querySelector('.ocv-error'))
    assert(window.document.body.textContent.includes('Submitted.'), window.document.querySelector('.ocv-error')?.textContent)
    const mobileCreate = backend.state.requests.filter(request => request.method === 'POST' && request.route === '/' + role + '/instances').at(-1)
    assert.equal(role === 'admin' ? mobileCreate.body.provider_id : mobileCreate.body.providerId, 4)
    if (role === 'admin') { assert.equal(mobileCreate.body.instance_type, 'container'); assert.equal(mobileCreate.body.image, 'idroid-arm64'); assert.equal(mobileCreate.body.memory, 8192); assert.equal(mobileCreate.body.disk, 40) }
    else { assert.equal(mobileCreate.body.imageId, 11); assert.equal(mobileCreate.body.memoryId, 'memory-8gb'); assert.equal(mobileCreate.body.diskId, 'disk-40gb') }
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
