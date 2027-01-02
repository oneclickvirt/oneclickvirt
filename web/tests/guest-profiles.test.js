import test from 'node:test'
import assert from 'node:assert/strict'

import {
  usesGuestConsole,
  usesWindowsLogin,
  filterGuestImages,
  isGuestImageSelectable,
  kernelVersionAtLeast
} from '../src/utils/guest-profiles.js'

const image = {
  id: 1,
  osType: 'ios',
  instanceType: 'container',
  architecture: 'arm64',
  minDiskMB: 40960
}

const capabilities = (overrides = {}) => ({
  guestProfiles: [{
    osType: 'ios',
    instanceType: 'container',
    guestArchitectures: ['arm64'],
    needSeccompUnconfined: true,
    minDiskMB: 40960,
    minKernelVersion: '5.13',
    requiresKnownHost: true
  }],
  hostCapabilities: {
    architecture: 'aarch64',
    kernelVersion: '6.8.0-1014-azure',
    seccompUnconfined: true,
    availableDiskMB: 51200,
    source: 'agent',
    ...overrides
  }
})

test('kernel version comparison accepts vendor suffixes and newer releases', () => {
  assert.equal(kernelVersionAtLeast('5.13.0-android12', '5.13'), true)
  assert.equal(kernelVersionAtLeast('6.8.0-1014-azure', '5.13'), true)
  assert.equal(kernelVersionAtLeast('5.12.19', '5.13'), false)
  assert.equal(kernelVersionAtLeast('', '5.13'), false)
  assert.equal(kernelVersionAtLeast('unknown', '5.13'), false)
})

test('iDroid image selection checks kernel and probed free disk', () => {
  assert.equal(isGuestImageSelectable(image, capabilities()), true)
  assert.equal(isGuestImageSelectable(image, capabilities({ kernelVersion: '5.12.19' })), false)
  assert.equal(isGuestImageSelectable(image, capabilities({ kernelVersion: '' })), false)
  assert.equal(isGuestImageSelectable(image, capabilities({ availableDiskMB: 40959 })), false)
  assert.equal(isGuestImageSelectable(image, capabilities({ availableDiskMB: 0 })), false)
  assert.deepEqual(filterGuestImages([image], capabilities({ availableDiskMB: 40959 })), [])
})

test('legacy guest profiles remain selectable when optional host probes are absent', () => {
  const legacyImage = { osType: 'android', instanceType: 'container', architecture: 'amd64' }
  const legacyCapabilities = {
    guestProfiles: [{
      osType: 'android',
      instanceType: 'container',
      guestArchitectures: ['amd64', 'arm64'],
      needBinder: true
    }]
  }
  assert.equal(isGuestImageSelectable(legacyImage, legacyCapabilities), true)
})

test('Windows container selection distinguishes Dockurr from privileged WDS', () => {
  const windows = { osType: 'windows', instanceType: 'container', architecture: 'amd64' }
  const wds = { ...windows, needKvm: true, needPrivileged: true }
  const dockurr = { ...windows, needKvm: true, variant: 'dockurr-windows', webConsole: true }
  const caps = {
    guestProfiles: [wds, dockurr],
    hostCapabilities: { architecture: 'amd64', kvmReadableWritable: true, privilegedContainers: false }
  }
  const desktop = { ...windows, name: 'windows-dockurr-10l' }
  const custom = { ...windows, name: 'custom', imageUrl: 'docker://dockurr/windows:11?local=1' }
  const images = [
    { ...desktop, url: 'docker://spiritlhl/wds:10' },
    { ...windows, url: 'docker://dockurr/windows-helper:11' },
    desktop, custom
  ]
  assert.deepEqual(filterGuestImages(images, caps), [desktop, custom])
  assert.deepEqual(filterGuestImages(images, { ...caps, guestProfiles: [wds] }), [])
  caps.hostCapabilities.kvmReadableWritable = false
  assert.deepEqual(filterGuestImages(images, caps), [])
})

test('Android container profiles select binder Redroid or KVM emulator requirements by image', () => {
  const androidCapabilities = {
    guestProfiles: [
      {
        osType: 'android',
        instanceType: 'container',
        variant: 'redroid',
        guestArchitectures: ['amd64', 'arm64'],
        needBinder: true,
        needPrivileged: true
      },
      {
        osType: 'android',
        instanceType: 'container',
        variant: 'kvm-emulator',
        guestArchitectures: ['amd64'],
        needKvm: true,
        minCpu: 8,
        minMemoryMB: 12288,
        minDiskMB: 16384
      }
    ],
    hostCapabilities: {
      architecture: 'amd64',
      binderLinux: false,
      privilegedContainers: true,
      kvmReadableWritable: true,
      availableDiskMB: 32768
    }
  }
  const redroid = { osType: 'android', instanceType: 'container', name: 'android-12.0.0-latest', url: 'docker://redroid/redroid:12.0.0-latest', architecture: 'amd64' }
  const emulator = { osType: 'android', instanceType: 'container', name: 'android-emulator-emulator_14.0', url: 'docker://budtmo/docker-android:emulator_14.0', architecture: 'amd64' }

  assert.equal(isGuestImageSelectable(redroid, androidCapabilities), false)
  assert.equal(isGuestImageSelectable(emulator, androidCapabilities), true)
  assert.equal(isGuestImageSelectable(emulator, {
    ...androidCapabilities,
    hostCapabilities: { ...androidCapabilities.hostCapabilities, kvmReadableWritable: false }
  }), false)
})

test('ARM ReDroid uses host AArch32 support, while 64-bit-only images remain eligible', () => {
  const providerCapabilities = {
    hostCapabilities: { architecture: 'arm64', binderLinux: true, privilegedContainers: true, arm32EL0: false, availableDiskMB: 65536 },
    guestProfiles: [
      { osType: 'android', instanceType: 'container', variant: 'redroid', guestArchitectures: ['amd64', 'arm64'], needBinder: true, needPrivileged: true },
      { osType: 'android', instanceType: 'container', variant: 'redroid-64only', guestArchitectures: ['amd64', 'arm64'], needBinder: true, needPrivileged: true }
    ]
  }
  const mixed = { osType: 'android', instanceType: 'container', name: 'android-12.0.0-latest', url: 'docker://redroid/redroid:12.0.0-latest', architecture: 'arm64' }
  const only64 = { ...mixed, name: 'android-12.0.0_64only-latest', url: 'docker://redroid/redroid:12.0.0_64only-latest' }
  assert.equal(isGuestImageSelectable(mixed, providerCapabilities), false)
  assert.equal(isGuestImageSelectable(only64, providerCapabilities), true)
})

test('ReDroid 16 needs compatible shared memory independently of ARM32 support', () => {
  const profile = { osType: 'android', instanceType: 'container', needBinder: true, needPrivileged: true }
  const only64 = { osType: 'android', instanceType: 'container', url: 'docker://redroid/redroid:16.0.0_64only-latest', architecture: 'arm64' }
  const caps = {
    hostCapabilities: { architecture: 'arm64', binderLinux: true, privilegedContainers: true, arm32EL0: false },
    guestProfiles: [
      { ...profile, variant: 'redroid-64only' },
      { ...profile, variant: 'redroid-16-64only', needAshmemCompat: true },
      { ...profile, variant: 'redroid-16', needAshmemCompat: true }
    ]
  }
  assert.equal(isGuestImageSelectable(only64, caps), false)
  caps.hostCapabilities.ashmemCompat = false
  assert.equal(isGuestImageSelectable(only64, caps), false)
  assert.equal(isGuestImageSelectable({ ...only64, url: only64.url.replace('16.', '15.') }, caps), true)
  caps.hostCapabilities.ashmemCompat = true
  assert.equal(isGuestImageSelectable(only64, caps), true)
  assert.equal(isGuestImageSelectable({ ...only64, url: only64.url.replace('_64only', '') }, caps), false)
})

test('VM image visibility does not depend on free space on the host root filesystem', () => {
  const vmImage = { osType: 'macos', instanceType: 'vm', architecture: 'amd64' }
  const vmCapabilities = {
    guestProfiles: [{
      osType: 'macos',
      instanceType: 'vm',
      guestArchitectures: ['amd64'],
      minDiskMB: 51200
    }],
    hostCapabilities: { architecture: 'amd64', availableDiskMB: 1024 }
  }
  assert.equal(isGuestImageSelectable(vmImage, vmCapabilities), true)
})

test('Docker macOS image selection requires KVM but works without privileged containers', () => {
  const macosImage = {
    osType: 'macos',
    instanceType: 'container',
    architecture: 'amd64',
    minMemoryMB: 6144,
    minDiskMB: 51200
  }
  const macosCapabilities = {
    guestProfiles: [{
      osType: 'macos',
      instanceType: 'container',
      guestArchitectures: ['amd64'],
      needKvm: true,
      needPrivileged: false,
      minCpu: 6,
      minMemoryMB: 6144,
      minDiskMB: 51200
    }],
    hostCapabilities: {
      architecture: 'amd64',
      kvmReadableWritable: true,
      privilegedContainers: true,
      availableDiskMB: 65536
    }
  }

  assert.equal(isGuestImageSelectable(macosImage, macosCapabilities), true)
  assert.equal(isGuestImageSelectable(macosImage, {
    ...macosCapabilities,
    hostCapabilities: { ...macosCapabilities.hostCapabilities, kvmReadableWritable: false }
  }), false)
  assert.equal(isGuestImageSelectable(macosImage, {
    ...macosCapabilities,
    hostCapabilities: { ...macosCapabilities.hostCapabilities, privilegedContainers: false }
  }), true)
  assert.equal(isGuestImageSelectable(macosImage, {
    ...macosCapabilities,
    hostCapabilities: { ...macosCapabilities.hostCapabilities, availableDiskMB: 50000 }
  }), false)
})

test('a controller rejection hides an otherwise valid guest', () => {
  const caps = capabilities()
  caps.guestProfiles[0].unavailableReason = 'insufficient host memory'
  assert.deepEqual(filterGuestImages([image], caps), [])
  delete caps.guestProfiles[0].unavailableReason
  assert.deepEqual(filterGuestImages([image], caps), [image])
})

test('server unavailable reason blocks a low-resource KVM emulator host', () => {
  const image = { osType: 'android', instanceType: 'container', architecture: 'amd64', name: 'android-emulator-emulator_14.0' }
  const caps = {
    guestProfiles: [{ osType: 'android', instanceType: 'container', variant: 'kvm-emulator', guestArchitectures: ['amd64'], minCpu: 8, minMemoryMB: 12288, minHostCpu: 8, minHostMemoryMB: 12288, needKvm: true, unavailableReason: 'host resources are below the emulator requirement' }],
    hostCapabilities: { architecture: 'amd64', totalCpuCores: 2, totalMemoryMB: 4096, kvmReadableWritable: true }
  }
  assert.equal(isGuestImageSelectable(image, caps), false)
})

test('only the original failing archive displays a read-only boot note in the image editor', async () => {
  const { readFileSync } = await import('node:fs')
  const { runInNewContext } = await import('node:vm')
  const { ref, computed, reactive } = await import('vue')
  const source = readFileSync(new URL('../src/view/admin/system-images/composables/useSystemImageManagement.js', import.meta.url), 'utf8')
    .replace(/^import [\s\S]*? from '[^']+'$/gm, '').replace('export function ', 'function ')
  let submitted
  const ui = runInNewContext(source + '\nuseSystemImageManagement()', {
    ref, reactive, computed,
    getOperatingSystemsByCategory: () => [], getDisplayName: name => name,
    useI18n: () => ({ t: key => key, locale: ref('zh-CN') }),
    ElMessage: { success: () => {}, error: assert.fail },
    systemImageApi: {
      update: async (_, data) => { submitted = data },
      getList: async () => ({ code: 200, data: { list: [], total: 0 } })
    }
  })
  const row = { id: 1, name: 'CentOS 7', url: 'https://example.org/centos-7-default_20170504_amd64.tar.zst', providerType: 'proxmox', instanceType: 'container', architecture: 'amd64', description: 'manual', bootWarning: 'requires_cgroup_v1' }
  ui.handleEdit(row)
  assert.equal(ui.editBootWarning.value, row.bootWarning)
  for (const key of ['url', 'providerType', 'instanceType', 'architecture']) {
    ui.form[key] = 'changed'
    assert.equal(ui.editBootWarning.value, '')
    ui.form[key] = row[key]
  }
  ui.formRef.value = { validate: async () => {}, resetFields: () => {} }
  ui.form.description = 'edited'
  await ui.handleSubmit()
  assert.equal(submitted.description, 'edited')
  assert(!Object.hasOwn(submitted, 'bootWarning'))
  ui.handleEdit({ ...row, url: 'docker://ghcr.io/tiann/idroid:v0.7.1', providerType: 'docker', architecture: 'arm64', bootWarning: 'idroid_display_unavailable' })
  assert.equal(ui.editBootWarning.value, 'idroid_display_unavailable')
  assert.equal(ui.form.description, 'manual')
  ui.form.url = 'docker://ghcr.io/tiann/idroid:v0.8'
  assert.equal(ui.editBootWarning.value, '')
  ui.handleEdit({ ...row, url: 'docker://budtmo/docker-android:emulator_14.0', providerType: 'docker', bootWarning: 'android_emulator_nested_anr' })
  assert.equal(ui.editBootWarning.value, 'android_emulator_nested_anr')
  assert.equal(ui.form.description, 'manual')
  ui.form.url = 'docker://budtmo/docker-android:emulator_playstore_14.0'
  assert.equal(ui.editBootWarning.value, '')
  ui.handleEdit({ ...row, bootWarning: undefined })
  assert.equal(ui.editBootWarning.value, '')
  ui.handleEdit(row)
  ui.handleCreate()
  assert.equal(ui.editBootWarning.value, '')
})

test('a Windows desktop login keeps the console and omits SSH actions', () => {
  const guest = { instanceType: 'container', providerType: 'docker', osType: 'windows', username: 'OCVUser', password: 'initial' }
  for (const providerType of ['docker', 'orbstack']) {
    assert.equal(usesWindowsLogin({ ...guest, providerType }), true)
    assert.equal(usesGuestConsole({ ...guest, providerType }), true)
  }
  for (const override of [{ username: 'root' }, { osType: 'debian' }, { instanceType: 'vm' }, { providerType: 'qemu' }]) {
    assert.equal(usesWindowsLogin({ ...guest, ...override }), false)
    assert.equal(usesGuestConsole({ ...guest, ...override }), false)
  }
})

test('other console guests without a managed login omit root SSH actions', () => {
  const vm = { instanceType: 'vm', providerType: 'proxmox', osType: 'windows' }
  for (const osType of ['windows', 'macos', 'android']) assert.equal(usesGuestConsole({ ...vm, osType }), true)
  for (const osType of ['ios', 'redroid', 'macos', 'windows']) {
    assert.equal(usesGuestConsole({ providerType: 'docker', instanceType: 'container', osType }), true)
  }
  for (const override of [{ osType: 'debian' }, { username: 'root' }, { password: 'configured' }, { providerType: 'qemu' }]) {
    assert.equal(usesGuestConsole({ ...vm, ...override }), false)
  }
})
