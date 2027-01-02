// Guest profile filtering is intentionally capability-driven. The server
// remains the final authority at creation time, while this helper prevents a
// user from selecting a profile that the last node probe already ruled out.

const normalizeArchitecture = (value) => {
  const normalized = String(value || '').trim().toLowerCase()
  if (['x86_64', 'x86-64', 'amd64'].includes(normalized)) return 'amd64'
  if (['aarch64', 'arm64', 'arm64-v8a'].includes(normalized)) return 'arm64'
  return normalized
}

const normalizeOsType = (value) => {
  const normalized = String(value || '').trim().toLowerCase()
  if (['idroid', 'iphone-os', 'ipad-os', 'ios'].includes(normalized)) return 'ios'
  if (['redroid', 'blissos', 'android'].includes(normalized)) return 'android'
  if (['darwin', 'mac', 'osx', 'macos'].includes(normalized)) return 'macos'
  return normalized
}

export const usesWindowsLogin = (instance) =>
  instance?.username === 'OCVUser' && normalizeOsType(instance.osType) === 'windows' &&
  (instance.instanceType || instance.type) === 'container' &&
  ['docker', 'orbstack'].includes(String(instance.providerType || '').toLowerCase())

// An installed Linux guest, a custom account and old records retain their
// existing login actions. Never synthesize a root/22 login for an installer.
export const usesGuestConsole = (instance) => {
  if (usesWindowsLogin(instance)) return true
  if (!instance || instance.username || instance.password) return false
  const os = normalizeOsType(instance.osType)
  const provider = String(instance.providerType || '').toLowerCase()
  const type = instance.instanceType || instance.type
  if (type === 'container' && ['docker', 'orbstack'].includes(provider)) {
    return ['ios', 'android', 'macos', 'windows'].includes(os)
  }
  if (type !== 'vm') return false
  if (provider === 'lxd' || provider === 'incus') return os === 'windows'
  return ['proxmox', 'proxmoxve'].includes(provider) && ['windows', 'macos', 'android'].includes(os)
}

const hasHostProbe = (host) => {
  if (!host || typeof host !== 'object') return false
  return Boolean(
    host.source ||
    Object.prototype.hasOwnProperty.call(host, 'totalCpuCores') ||
    host.observedAt ||
    host.kernelVersion ||
    host.architecture ||
    Object.prototype.hasOwnProperty.call(host, 'availableDiskMB') ||
    Object.prototype.hasOwnProperty.call(host, 'kvmReadableWritable') ||
    Object.prototype.hasOwnProperty.call(host, 'binderLinux') ||
    Object.prototype.hasOwnProperty.call(host, 'privilegedContainers') ||
    Object.prototype.hasOwnProperty.call(host, 'seccompUnconfined')
  )
}

const matchesArchitecture = (profile, image, provider, host) => {
  const expected = normalizeArchitecture(image?.architecture)
  const hostArchitecture = normalizeArchitecture(host?.architecture || provider?.architecture)
  if (!expected || !hostArchitecture) return true
  if (profile?.requiresKnownHost && !host?.architecture) return false
  return expected === hostArchitecture
}

const meetsBooleanRequirement = (profile, host, profileField, hostField) => {
  if (!profile?.[profileField]) return true
  // Old agents have no probe. Preserve their existing choices, apart from
  // profiles that explicitly require a known host such as iDroid.
  if (!hasHostProbe(host)) return true
  return Boolean(host[hostField])
}

const parseKernelVersion = (value) => {
  const match = String(value || '').trim().match(/^\d+(?:\.\d+)+/)
  if (!match) return null
  const parts = match[0].split('.').map(part => Number(part))
  return parts.every(Number.isSafeInteger) ? parts : null
}

export function kernelVersionAtLeast(actual, minimum) {
  const actualParts = parseKernelVersion(actual)
  const minimumParts = parseKernelVersion(minimum)
  if (!actualParts || !minimumParts) return false

  const count = Math.max(actualParts.length, minimumParts.length)
  for (let index = 0; index < count; index += 1) {
    const actualPart = actualParts[index] || 0
    const minimumPart = minimumParts[index] || 0
    if (actualPart !== minimumPart) return actualPart > minimumPart
  }
  return true
}

export function guestProfileForImage(image, capabilities = {}) {
  const profiles = Array.isArray(capabilities?.guestProfiles) ? capabilities.guestProfiles : []
  const osType = normalizeOsType(image?.osType || image?.OSType)
  const instanceType = String(image?.instanceType || '').trim().toLowerCase()
  const candidates = profiles.filter(candidate => (
    normalizeOsType(candidate?.osType) === osType &&
    String(candidate?.instanceType || '').trim().toLowerCase() === instanceType
  ))
  if (candidates.length <= 1) return candidates[0] || null

  const url = String(image?.url || image?.imageUrl || '').trim().toLowerCase().split('?')[0]
  const identity = url.startsWith('docker://') ? url : [image?.name, image?.image, url].join(' ').toLowerCase()
  let variant = ''
  if (osType === 'windows' && instanceType === 'container') {
    const dockurr = url.startsWith('docker://')
      ? /^docker:\/\/dockurr\/windows(?::|$)/.test(url)
      : String(image?.name || image?.image || '').trim().toLowerCase().startsWith('windows-dockurr-')
    if (dockurr) variant = 'dockurr-windows'
  }
  if (osType === 'android' && instanceType === 'container') {
    variant = identity.includes('budtmo/docker-android') || identity.includes('android-emulator-')
      ? 'kvm-emulator'
      : (identity.includes('_64only') ? 'redroid-64only' : 'redroid')
    const tag = url ? url.replace(/^docker:\/\/redroid\/redroid:/, '') : identity.trim().replace(/^android-/, '')
    if (tag === '16.0.0-latest') variant = 'redroid-16'
    if (tag === '16.0.0_64only-latest') variant = 'redroid-16-64only'
  }
  return candidates.find(candidate => candidate?.variant === variant) ||
    candidates.find(candidate => !candidate?.variant) || candidates[0]
}

export function getGuestResourceRequirements(image, capabilities = {}) {
  const profile = guestProfileForImage(image, capabilities)
  return {
    minCpu: Math.max(Number(image?.minCpu) || 0, Number(profile?.minCpu) || 0),
    minMemoryMB: Math.max(Number(image?.minMemoryMB) || 0, Number(profile?.minMemoryMB) || 0),
    minDiskMB: Math.max(Number(image?.minDiskMB) || 0, Number(profile?.minDiskMB) || 0),
    minKernelVersion: profile?.minKernelVersion || ''
  }
}

export function isGuestImageSelectable(image, capabilities = {}, provider = {}) {
  const profile = guestProfileForImage(image, capabilities)
  const profiles = Array.isArray(capabilities?.guestProfiles) ? capabilities.guestProfiles : []
  if (!profiles.length) return true
  if (!profile) return true
  if (profile.unavailableReason) return false

  const host = capabilities?.hostCapabilities
  if (['redroid', 'redroid-16'].includes(profile.variant) && normalizeArchitecture(host?.architecture) === 'arm64' && host.arm32EL0 === false) return false
  if (profile.needAshmemCompat && host?.ashmemCompat !== true) return false
  if (profile.requiresKnownHost && (!hasHostProbe(host) || !host?.architecture)) return false
  if (!matchesArchitecture(profile, image, provider, host)) return false
  if (profile.minKernelVersion) {
    if (!host?.kernelVersion || !kernelVersionAtLeast(host.kernelVersion, profile.minKernelVersion)) return false
  }
  const availableDiskMB = Number(host?.availableDiskMB) || 0
  const minimumDiskMB = Number(profile.minDiskMB) || 0
  if (profile.instanceType === 'container') {
    if (profile.requiresKnownHost && minimumDiskMB > 0 && availableDiskMB <= 0) return false
    if (availableDiskMB > 0 && minimumDiskMB > availableDiskMB) return false
  }
  if (!meetsBooleanRequirement(profile, host, 'needKvm', 'kvmReadableWritable')) return false
  if (!meetsBooleanRequirement(profile, host, 'needBinder', 'binderLinux')) return false
  if (!meetsBooleanRequirement(profile, host, 'needPrivileged', 'privilegedContainers')) return false
  if (!meetsBooleanRequirement(profile, host, 'needSeccompUnconfined', 'seccompUnconfined')) return false

  return true
}

export function filterGuestImages(images, capabilities = {}, provider = {}) {
  return (Array.isArray(images) ? images : []).filter(image => (
    isGuestImageSelectable(image, capabilities, provider)
  ))
}

export { normalizeArchitecture, normalizeOsType }
