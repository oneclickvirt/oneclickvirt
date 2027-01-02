import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { runInNewContext } from 'node:vm'
import { ref, reactive, computed } from 'vue'
import { imageSetup } from '../src/utils/image-setup.js'
import zh from '../src/i18n/locales/zh-CN/admin/systemImages.js'
import en from '../src/i18n/locales/en-US/admin/systemImages.js'

test('image choices translate every stage and do not mix languages after switching locale', () => {
  const modes = ['unattended', 'host_required', 'limited', 'environment', 'network', 'installer',
    'boot', 'auto_install', 'auto_init', 'check_desktop', 'unverified']
  assert.deepEqual(Object.keys(zh.setup).sort(), modes.sort())
  assert.deepEqual(Object.keys(en.setup).sort(), modes.sort())
  const locale = ref('zh-CN')
  const row = reactive({ descriptionZh: '首次配置', descriptionEn: 'First boot', description: 'old entry' })
  const setup = computed(() => imageSetup(row, locale.value))
  for (const mode of modes) {
    row.setupMode = mode
    locale.value = 'zh-CN'
    assert.equal(setup.value.mode, mode)
    assert.equal(setup.value.description, '首次配置')
    assert.match(zh.setup[mode], /\p{Script=Han}/u)
    locale.value = 'en-US'
    assert.equal(setup.value.description, 'First boot')
    assert.doesNotMatch(en.setup[mode], /\p{Script=Han}/u)
    assert.equal(setup.value.type === 'success', mode === 'unattended')
  }
  assert.equal(imageSetup({ setupMode: 'constructor' }, 'en-US').mode, 'unverified')
  assert.equal(imageSetup({ description: 'Legacy' }, 'zh-CN').description, '')
  assert.equal(imageSetup({ description: '备注' }, 'en-US').description, '')
  assert.equal(imageSetup({ description: 'Legacy' }, 'en-US').description, 'Legacy')
})

test('image editor accepts runtime refs and only saves changed language overrides', async () => {
  const source = readFileSync(new URL('../src/view/admin/system-images/composables/useSystemImageManagement.js', import.meta.url), 'utf8')
    .replace(/^import [\s\S]*? from '[^']+'$/gm, '').replace('export function ', 'function ')
  let saved
  const ui = runInNewContext(source + '\nuseSystemImageManagement()', {
    ref, reactive, computed, URL, getOperatingSystemsByCategory: () => [], getDisplayName: value => value,
    useI18n: () => ({ t: key => key, locale: ref('zh-CN') }),
    ElMessage: { success: () => {}, error: assert.fail },
    systemImageApi: {
      update: async (_, data) => { saved = data },
      getList: async () => ({ code: 200, data: { list: [], total: 0 } })
    }
  })
  const row = { id: 1, providerType: 'docker', instanceType: 'container', url: 'docker://redroid/redroid:14.0.0-latest',
    description: 'old', descriptionZh: '系统说明', descriptionEn: 'System guidance', setupMode: 'unattended' }
  ui.handleEdit(row)
  const validate = ui.rules.url[1].validator
  assert(validate(null, row.url))
  assert(validate(null, 'docker://ghcr.io/tiann/idroid:v0.15.2'))
  assert(validate(null, 'https://example.org/foo.iso'))
  assert(!validate(null, 'docker://'))
  assert(!validate(null, 'javascript:alert(1)'))
  ui.form.providerType = 'proxmox'
  assert(!validate(null, row.url))
  ui.form.providerType = 'docker'
  ui.formRef.value = { validate: async () => {}, resetFields: () => {} }
  ui.form.descriptionZh = '自定义'
  await ui.handleSubmit()
  assert.equal(saved.descriptionZh, '自定义')
  for (const key of ['descriptionEn', 'description', 'setupMode']) assert(!Object.hasOwn(saved, key))
  ui.handleEdit(row)
  ui.form.descriptionEn = ''
  await ui.handleSubmit()
  assert.equal(saved.descriptionEn, '')
  assert(!Object.hasOwn(saved, 'descriptionZh'))
  ui.handleCreate()
  assert.equal(ui.form.descriptionZh, '')
  assert.equal(ui.form.descriptionEn, '')
})
