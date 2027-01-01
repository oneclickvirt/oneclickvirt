import test from 'node:test'
import vm from 'node:vm'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

const component = readFileSync(
  resolve(process.cwd(), 'src/components/VNCDialog.vue'),
  'utf8'
)
const consoleApi = readFileSync(resolve(process.cwd(), 'src/api/console.js'), 'utf8')
const terminal = readFileSync(resolve(process.cwd(), 'src/components/ConsoleTerminal.vue'), 'utf8')
const capabilityNormalizer = readFileSync(resolve(process.cwd(), 'src/utils/consoleCapabilities.js'), 'utf8')
const adminInstances = readFileSync(resolve(process.cwd(), 'src/view/admin/instances/index.vue'), 'utf8')
const instanceDetail = readFileSync(resolve(process.cwd(), 'src/view/user/instances/detail.vue'), 'utf8')
const overviewCard = readFileSync(resolve(process.cwd(), 'src/view/user/instances/components/InstanceOverviewCard.vue'), 'utf8')

test('console capability loading waits for an explicit protocol choice', () => {
  const match = component.match(/async function loadConsoleInfo\(\) \{([\s\S]*?)\n}\n\nasync function connectVNC/)
  assert.ok(match, 'loadConsoleInfo body should be available')
  assert.doesNotMatch(match[1], /connectVNC\(/)
  assert.doesNotMatch(match[1], /repairConsole\(/)
  assert.match(component, /const hasSelectableCapability = capabilities\.value\.some/)
  assert.match(component, /selectedProtocol\.value = !hasSelectableCapability/)
  assert.match(component, /@click="selectProtocol\(capability\.protocol\)"/)
})

test('legacy protocol lists still expose every advertised console choice', () => {
  assert.match(component, /normalizeConsoleCapabilities/)
  assert.match(capabilityNormalizer, /const listedProtocols = Array\.isArray\(info\?\.protocols\)/)
  assert.match(capabilityNormalizer, /add\(info\?\.protocol, true\)/)
  assert.match(component, /selectedProtocol\.value = !hasSelectableCapability/)
})

test('unavailable live probes surface their diagnostic without opening a session', () => {
  const match = component.match(/function setCapabilities\(info\) \{([\s\S]*?)\n}\n\nasync function loadConsoleInfo/)
  assert.ok(match, 'setCapabilities body should be available')
  assert.match(match[1], /hasSelectableCapability/)
  assert.match(match[1], /capabilities\.value\[0\]\?\.protocol/)
  assert.doesNotMatch(match[1], /connectVNC\(/)
  assert.doesNotMatch(match[1], /prepareSPICE\(/)
})

test('an unavailable protocol remains selectable only to show its diagnostic', () => {
  assert.match(component, /:disabled="loadingCapabilities"/)
  assert.doesNotMatch(component, /:disabled="!capability\.available/)
  const match = component.match(/async function selectProtocol\(protocol\) \{([\s\S]*?)\n}\n\nasync function repairConsole/)
  assert.ok(match, 'selectProtocol body should be available')
  assert.match(match[1], /protocol === 'vnc' && capability\.available/)
  assert.match(match[1], /protocol === 'spice' && capability\.available/)
})

test('selecting VNC is the action that starts noVNC', () => {
  const match = component.match(/async function selectProtocol\(protocol\) \{([\s\S]*?)\n}\n\nasync function repairConsole/)
  assert.ok(match, 'selectProtocol body should be available')
  assert.match(match[1], /protocol === 'vnc' && capability\.available/)
  assert.match(match[1], /await connectVNC\(\)/)
  assert.doesNotMatch(match[1], /repairConsole\(/)
})

test('switching between terminal protocols creates a fresh console session', () => {
  assert.match(component, /<ConsoleTerminal\s+[^>]*:key="selectedProtocol"/)
})

test('serial terminals suppress xterm cursor-position replies before forwarding input', () => {
  assert.match(terminal, /createSerialConsoleInputFilter/)
  assert.match(terminal, /filterSerialInput\(data\)/)
  assert.match(terminal, /function sendTerminalInput\(data\)/)
  // Menu paste must enter xterm's input path, whose onData handler applies
  // the same serial reply filter as typed and native pasted input.
  assert.match(terminal, /if \(text === null\) return false/)
  assert.match(terminal, /websocket\?\.readyState === WebSocket\.OPEN\) \{\s*terminal\.paste\(text\)/)
  assert.match(terminal, /terminal\.onData\(data => \{\s*sendTerminalInput\(data\)/)
  assert.match(terminal, /terminal\.parser\.registerCsiHandler\(\{ final: 'n' \}/)
  assert.match(terminal, /status === 5 \|\| status === 6/)
  assert.match(terminal, /schedulePendingSerialInputFlush\(\)/)
})

test('admin console mounts with an already-open dialog and still loads capabilities', () => {
  assert.match(component, /watch\(\(\) => props\.modelValue, async visible =>/)
  assert.match(component, /\}, \{ immediate: true \}\)/)
})

test('selected VNC and SPICE failures keep the server diagnostic visible', () => {
  assert.match(component, /function reportConsoleError\(message, attempt = connectionAttempt\)/)
  assert.match(component, /event\.detail\?\.reason \|\| event\.detail\?\.message \|\| t\('user\.instanceDetail\.vncDisconnected'\)/)
  assert.match(component, /async function prepareSPICE\(\)/)
  assert.match(component, /fetch\(spiceAssetUrl\.value/)
  assert.match(component, /v-if="selectedCapability\?\.available && status === 'error' && statusMessage"/)
})

test('console clients select their endpoint scope without changing Web SSH', () => {
  assert.match(consoleApi, /\/v1\/admin\/instances\/\$\{encodeURIComponent\(instanceId\)\}\/console/)
  assert.match(consoleApi, /\/v1\/public\/instance-shares\/\$\{encodeURIComponent\(shareToken \|\| ''\)\}\/console/)
	assert.doesNotMatch(consoleApi, /sessionStorage\.getItem\('token'\)/)
	assert.doesNotMatch(consoleApi, /token=\$\{encodeURIComponent/)
  assert.match(component, /scope: \{ type: String, default: 'user' \}/)
  assert.match(terminal, /props\.scope !== 'share' && !token/)

  const sshSection = overviewCard.match(/<!-- Web SSH按钮 -->[\s\S]*?<\/el-button>/)
  assert.ok(sshSection, 'Web SSH section should remain present')
  assert.match(sshSection[0], /!instance\.hasSshMapping && instance\.networkType === 'no_port_mapping'/)
})

test('admin and shared views expose the same protocol chooser', () => {
  assert.match(adminInstances, /@click="openConsole\(scope\.row\)"/)
  assert.match(adminInstances, /scope="admin"/)
  assert.doesNotMatch(instanceDetail, /<VNCDialog\s+v-if="!isShareMode"/)
  assert.match(instanceDetail, /:scope="isShareMode \? 'share' : 'user'"/)
  assert.match(overviewCard, /v-if="instance\.status === 'running'"/)
})

const modes = readFileSync(resolve(process.cwd(), 'src/components/ConsoleViewModes.vue'), 'utf8')

test('console display controls are shared by graphical, SSH and provider sessions', () => {
  for (const file of ['VNCDialog', 'GlobalSSHManager', 'AdminProviderTerminal']) {
    const source = readFileSync(resolve(process.cwd(), 'src/components', file + '.vue'), 'utf8')
    assert.match(source, /<ConsoleViewModes/)
  }
  assert.match(component, /:fullscreen="consoleViewMode === 'browser'"/)
  assert.match(modes, /setConsoleViewMode\('normal'\)/)
  assert.match(modes, /setConsoleViewMode\('browser'\)/)
  assert.match(modes, /consoleViewExitScreen/)
  assert.match(modes, /addEventListener\('fullscreenchange', handleConsoleFullscreenChange\)/)
  assert.match(modes, /removeEventListener\('fullscreenchange', handleConsoleFullscreenChange\)/)
})

function viewSession() {
  const consoleViewMode = { value: 'normal' }
  const messages = []
  const document = {
    fullscreenElement: null,
    async exitFullscreen() { this.fullscreenElement = null }
  }
  const dialog = { async requestFullscreen() { document.fullscreenElement = this } }
  const context = vm.createContext({
    document, dialog, consoleViewMode, t: key => key,
    ElMessage: { warning: key => messages.push(key), error: key => messages.push(key) }
  })
  const start = modes.indexOf('function isConsoleFullscreen()')
  const end = modes.indexOf('watch(() => props.visible', start)
  assert.ok(start > 0 && end > start)
  vm.runInContext(modes.slice(start, end), context)
  return { context, consoleViewMode, document, dialog, messages }
}

test('switching view modes and pressing Escape leaves the session open', async () => {
  const { context, consoleViewMode, document, dialog } = viewSession()
  await context.setConsoleViewMode('screen')
  assert.equal(document.fullscreenElement, dialog)
  assert.equal(consoleViewMode.value, 'screen')
  await context.setConsoleViewMode('browser')
  context.handleConsoleFullscreenChange()
  assert.equal(document.fullscreenElement, null)
  assert.equal(consoleViewMode.value, 'browser')
  let stopped = 0
  const escape = { key: 'Escape', stopPropagation() { stopped++ } }
  context.handleConsoleEscape(escape)
  assert.equal(consoleViewMode.value, 'normal')
  context.handleConsoleEscape(escape)
  assert.equal(stopped, 1)
  await context.setConsoleViewMode('screen')
  await document.exitFullscreen()
  context.handleConsoleFullscreenChange()
  assert.equal(consoleViewMode.value, 'normal')
})

test('hidden consoles never claim or exit another dialog’s fullscreen session', async () => {
  const { context, document, consoleViewMode } = viewSession()
  context.dialog = null
  context.handleConsoleFullscreenChange()
  assert.equal(consoleViewMode.value, 'normal')
  const other = {}
  document.fullscreenElement = other
  await context.setConsoleViewMode('normal')
  assert.equal(document.fullscreenElement, other)
})

test('browser fullscreen denial preserves the actual view mode', async () => {
  const { context, consoleViewMode, document, messages } = viewSession()
  await context.setConsoleViewMode('browser')
  document.fullscreenEnabled = false
  await context.setConsoleViewMode('screen')
  assert.equal(consoleViewMode.value, 'browser')
  document.fullscreenEnabled = true
  await context.setConsoleViewMode('screen')
  document.exitFullscreen = async () => { throw new Error('denied') }
  await context.setConsoleViewMode('normal')
  assert.equal(consoleViewMode.value, 'screen')
  assert.deepEqual(messages, [
    'user.instanceDetail.consoleViewFullscreenUnavailable',
    'user.instanceDetail.consoleViewFullscreenFailed'
  ])
})

test('the shared chooser labels detected native SSH without changing Web SSH', () => {
  assert.match(component, /ssh: t\('user\.instanceDetail\.consoleSsh'\)/)
  assert.match(component, /telnet: t\('user\.instanceDetail\.consoleTelnet'\)/)
  assert.match(overviewCard, /<!-- Web SSH按钮 -->/)
})
