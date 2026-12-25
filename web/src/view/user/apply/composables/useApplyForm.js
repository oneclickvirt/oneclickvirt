// apply/index.vue - 申请表单状态、规格数据与提交逻辑
import { ref, reactive, computed, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { ElMessage, ElMessageBox } from 'element-plus'
import { selectableNetworkTypes, selectProviderNetworkType, NETWORK_TYPE_KEYS } from '@/utils/networkType'
import { createImageRequestGuard } from '@/utils/applyImageRequest'
import {
  getUserLimits,
  getFilteredImages,
  getInstanceConfig,
  createInstance,
  redeemCode,
  getProviderGPUs
} from '@/api/user'
import { filterGuestImages, getGuestResourceRequirements, normalizeArchitecture } from '@/utils/guest-profiles'

/**
 * @param {import('vue').Ref} selectedProvider - from useApplyProviders
 * @param {import('vue').Ref} providerCapabilities - from useApplyProviders
 * @param {Function} loadProviderCapabilities - from useApplyProviders
 * @param {Function} canCreateInstanceType - from useApplyProviders
 */
export function useApplyForm(selectedProvider, providerCapabilities, loadProviderCapabilities, canCreateInstanceType) {
  const { t } = useI18n()
  const router = useRouter()

  const submitting = ref(false)
  const redeemCodeInput = ref('')
  const redeemSubmitting = ref(false)
  const availableImages = ref([])
  const formRef = ref()

  const instanceConfig = ref({
    cpuSpecs: [],
    memorySpecs: [],
    diskSpecs: [],
    bandwidthSpecs: []
  })

  const userLimits = reactive({
    level: 1,
    maxInstances: 0,
    usedInstances: 0,
    containerCount: 0,
    vmCount: 0,
    maxCpu: 0,
    usedCpu: 0,
    maxMemory: 0,
    usedMemory: 0,
    maxDisk: 0,
    usedDisk: 0,
    maxBandwidth: 0,
    usedBandwidth: 0,
    maxTraffic: 0,
    usedTraffic: 0
  })

  const configForm = reactive({
    type: 'container',
    networkType: '',
    imageId: '',
    cpuId: '',
    memoryId: '',
    diskId: '',
    bandwidthId: '',
    description: '',
    // GPU passthrough: native on LXD/Incus, best-effort on Docker-family providers.
    gpuEnabled: false,
    gpuDeviceIds: ''
  })

  const availableNetworkTypes = computed(() => selectedProvider.value ? selectableNetworkTypes(selectedProvider.value) : [])
  const imageRequests = createImageRequestGuard(() => JSON.stringify([selectedProvider.value?.id, configForm.type]))
  watch(() => [selectedProvider.value?.id, configForm.type], () => {
    imageRequests.invalidate()
    availableImages.value = []
    configForm.imageId = ''
  }, { flush: 'sync' })
  watch(() => [selectedProvider.value?.id, selectedProvider.value?.networkType, selectedProvider.value?.allowedNetworkTypes], (_current, previous = []) => {
    configForm.networkType = selectProviderNetworkType(selectedProvider.value, configForm.networkType, previous[0])
  }, { immediate: true, deep: true })

  const configRules = computed(() => ({
    type: [{ required: true, message: t('user.apply.pleaseSelectInstanceType'), trigger: 'change' }],
    networkType: [{ required: true, message: t('user.apply.selectNetworkType'), trigger: 'change' }],
    imageId: [{ required: true, message: t('user.apply.pleaseSelectSystemImage'), trigger: 'change' }],
    cpuId: [{ required: true, message: t('user.apply.pleaseSelectCpuSpec'), trigger: 'change' }],
    memoryId: [{ required: true, message: t('user.apply.pleaseSelectMemorySpec'), trigger: 'change' }],
    diskId: [{ required: true, message: t('user.apply.pleaseSelectDiskSpec'), trigger: 'change' }],
    bandwidthId: [{ required: true, message: t('user.apply.pleaseSelectBandwidthSpec'), trigger: 'change' }]
  }))

  // ── GPU state (cached from backend, populated on provider selection) ──
  const gpuLoading = ref(false)
  const detectedGpus = ref([])       // [{index, name, vendor, id, ...}]
  const selectedGpuIndices = ref([]) // indices of selected GPUs
  const gpuInfoMsg = ref('')         // informational message (e.g. "not yet detected")
  let gpuRequestSeq = 0

  // ── Formatters ────────────────────────────────────

  // eslint-disable-next-line no-unused-vars
  const canSelectSpec = (_specType, _spec) => true

  const formatCpuSpecName = (spec) => {
    // Check if spec has a cores field or if the name is purely numeric (e.g. "2" -> "2 cores")
    if (spec.cores || (spec.name && /^\d+$/.test(spec.name.trim()))) {
      const coreCount = spec.cores || parseInt(spec.name)
      return `${coreCount}${t('user.apply.cores')}`
    }
    return spec.name
  }

  const formatImageRequirements = (image) => {
    const capabilities = selectedProvider.value
      ? providerCapabilities.value[selectedProvider.value.id] || {}
      : {}
    const requirements = getGuestResourceRequirements(image, capabilities)
    if (!requirements.minMemoryMB || !requirements.minDiskMB) return ''
    const memoryMB = requirements.minMemoryMB
    const diskGB = Math.round(requirements.minDiskMB / 1024 * 10) / 10
    return `≥${memoryMB}MB / ${diskGB}GB`
  }

  // ── Computed specs ────────────────────────────────

  const availableCpuSpecs = computed(() => {
    const specs = instanceConfig.value.cpuSpecs || []
    const image = availableImages.value.find(item => item.id === configForm.imageId)
    const capabilities = selectedProvider.value
      ? providerCapabilities.value[selectedProvider.value.id] || {}
      : {}
    const minCpu = getGuestResourceRequirements(image, capabilities).minCpu
    return specs
      .filter(spec => !minCpu || Number(spec.cores || 0) >= minCpu)
      .map(spec => ({ ...spec, name: formatCpuSpecName(spec) }))
  })

  const selectedImageInfo = computed(() => {
    if (!configForm.imageId) return null
    return availableImages.value.find(img => img.id === configForm.imageId)
  })

  const availableMemorySpecs = computed(() => {
    const allSpecs = instanceConfig.value.memorySpecs || []
    if (configForm.imageId) {
      const selectedImage = availableImages.value.find(img => img.id === configForm.imageId)
      if (selectedImage) {
        const capabilities = selectedProvider.value
          ? providerCapabilities.value[selectedProvider.value.id] || {}
          : {}
        const { minMemoryMB } = getGuestResourceRequirements(selectedImage, capabilities)
        if (minMemoryMB) return allSpecs.filter(spec => spec.sizeMB >= minMemoryMB)
      }
    }
    return allSpecs
  })

  const availableDiskSpecs = computed(() => {
    const allSpecs = instanceConfig.value.diskSpecs || []
    if (configForm.imageId) {
      const selectedImage = availableImages.value.find(img => img.id === configForm.imageId)
      if (selectedImage) {
        const capabilities = selectedProvider.value
          ? providerCapabilities.value[selectedProvider.value.id] || {}
          : {}
        const { minDiskMB } = getGuestResourceRequirements(selectedImage, capabilities)
        const isContainerImage = String(selectedImage.instanceType || '').toLowerCase() === 'container'
        const availableHostDiskMB = isContainerImage
          ? Number(capabilities.hostCapabilities?.availableDiskMB) || 0
          : 0
        if (minDiskMB || availableHostDiskMB) {
          return allSpecs.filter(spec => (
            (!minDiskMB || spec.sizeMB >= minDiskMB) &&
            (!availableHostDiskMB || spec.sizeMB <= availableHostDiskMB)
          ))
        }
      }
    }
    return allSpecs
  })

  const availableBandwidthSpecs = computed(() => instanceConfig.value.bandwidthSpecs || [])
  const errorMessage = (error, fallback) => error?.details || error?.message || fallback
  const toArray = (payload) => {
    if (Array.isArray(payload)) return payload
    if (Array.isArray(payload?.list)) return payload.list
    if (Array.isArray(payload?.items)) return payload.items
    if (Array.isArray(payload?.records)) return payload.records
    return []
  }

  // ── Data loaders ───────────────────────────────

  const loadUserLimits = async () => {
    try {
      const response = await getUserLimits()
      if (response.code === 200) {
        Object.assign(userLimits, response.data)
      } else {
        console.warn('获取用户限制失败:', response.message)
      }
    } catch (error) {
      console.error('获取用户限制失败:', error)
      ElMessage.error(errorMessage(error, t('user.apply.loadLimitsFailed')))
    }
  }

  const loadInstanceConfig = async (providerId = null) => {
    try {
      const response = await getInstanceConfig(providerId)
      if (response.code === 200) {
        Object.assign(instanceConfig.value, response.data)
      } else {
        console.warn('获取实例配置失败:', response.message)
      }
    } catch (error) {
      console.error('获取实例配置失败:', error)
      ElMessage.error(errorMessage(error, t('user.apply.loadConfigFailed')))
    }
  }

  const loadFilteredImages = async () => {
    const isCurrent = imageRequests.begin()
    if (!selectedProvider.value || !configForm.type) {
      availableImages.value = []
      return
    }
    const providerId = selectedProvider.value.id
    const instanceType = configForm.type
    try {
      let capabilities = providerCapabilities.value[providerId]
      if (!capabilities) {
        await loadProviderCapabilities(providerId)
        if (!isCurrent()) return
        capabilities = providerCapabilities.value[providerId]
      }
      const response = await getFilteredImages({
        provider_id: providerId,
        instance_type: instanceType,
        architecture: normalizeArchitecture(
          capabilities?.hostCapabilities?.architecture || capabilities?.architecture || 'amd64'
        )
      })
      if (!isCurrent()) return
      if (response.code === 200) {
        const images = toArray(response.data)
        availableImages.value = filterGuestImages(images, capabilities, selectedProvider.value)
        if (configForm.imageId && !availableImages.value.some(image => image.id === configForm.imageId)) {
          configForm.imageId = ''
        }
      } else {
        availableImages.value = []
        console.warn('获取过滤镜像失败:', response.message)
      }
    } catch (error) {
      if (!isCurrent()) return
      console.error('获取过滤镜像失败:', error)
      availableImages.value = []
      ElMessage.error(errorMessage(error, t('user.apply.loadImagesFailed')))
    }
  }

  // ── Spec helpers ───────────────────────────────

  const autoSelectFirstAvailableSpecs = () => {
    if (availableCpuSpecs.value.length > 0 && !configForm.cpuId) {
      configForm.cpuId = availableCpuSpecs.value[0].id
    }
    if (availableMemorySpecs.value.length > 0 && !configForm.memoryId) {
      configForm.memoryId = availableMemorySpecs.value[0].id
    }
    if (availableDiskSpecs.value.length > 0 && !configForm.diskId) {
      configForm.diskId = availableDiskSpecs.value[0].id
    }
    if (availableBandwidthSpecs.value.length > 0 && !configForm.bandwidthId) {
      configForm.bandwidthId = availableBandwidthSpecs.value[0].id
    }
  }

  const onInstanceTypeChange = async () => {
    if (selectedProvider.value && configForm.type) {
      const providerId = selectedProvider.value.id
      const instanceType = configForm.type
      await loadProviderCapabilities(providerId)
      if (!selectedProvider.value || selectedProvider.value.id !== providerId || configForm.type !== instanceType) return
      const capabilities = providerCapabilities.value[providerId] || {}
      const supportedTypes = capabilities.supportedTypes || []
      const supportsContainer = supportedTypes.length > 0 ? supportedTypes.includes('container') : selectedProvider.value.containerEnabled
      const supportsVM = supportedTypes.length > 0 ? supportedTypes.includes('vm') : selectedProvider.value.vmEnabled
      const containerSlots = capabilities.availableContainerSlots ?? selectedProvider.value.availableContainerSlots
      const vmSlots = capabilities.availableVMSlots ?? selectedProvider.value.availableVMSlots
      if (configForm.type === 'container') {
        if (!supportsContainer) {
          ElMessage.warning(t('user.apply.nodeNotSupportContainer'))
          configForm.type = 'vm'
          return
        }
        if (containerSlots !== -1 && containerSlots <= 0) {
          ElMessage.warning(t('user.apply.nodeContainerSlotsFull'))
          if (
            supportsVM &&
            (vmSlots === -1 || vmSlots > 0)
          ) {
            configForm.type = 'vm'
            ElMessage.info(t('user.apply.autoSwitchToVM'))
          } else {
            selectedProvider.value = null
            ElMessage.warning(t('user.apply.nodeResourceInsufficient'))
            return
          }
        }
      } else if (configForm.type === 'vm') {
        if (!supportsVM) {
          ElMessage.warning(t('user.apply.nodeNotSupportVM'))
          configForm.type = 'container'
          return
        }
        if (vmSlots !== -1 && vmSlots <= 0) {
          ElMessage.warning(t('user.apply.nodeVMSlotsFull'))
          if (
            supportsContainer &&
            (containerSlots === -1 || containerSlots > 0)
          ) {
            configForm.type = 'container'
            ElMessage.info(t('user.apply.autoSwitchToContainer'))
          } else {
            selectedProvider.value = null
            ElMessage.warning(t('user.apply.nodeResourceInsufficient'))
            return
          }
        }
      }
      await loadFilteredImages()
    }
    autoSelectFirstAvailableSpecs()
  }

  // ── Submission ─────────────────────────────────

  // Build gpuDeviceIds string from selected GPU indices
  const buildGpuDeviceIds = () => {
    if (!configForm.gpuEnabled) return ''
    if (selectedGpuIndices.value.length > 0) return selectedGpuIndices.value.join(',')
    return (configForm.gpuDeviceIds || '').trim()
  }

  const submitApplication = async () => {
    if (submitting.value) {
      ElMessage.warning(t('user.apply.submitInProgress'))
      return
    }
    if (!selectedProvider.value) {
      ElMessage.warning(t('user.apply.pleaseSelectProvider'))
      return
    }
    if (!canCreateInstanceType(configForm.type)) {
      ElMessage.error(t('user.apply.instanceTypeNotSupported'))
      return
    }
    if (!availableNetworkTypes.value.includes(configForm.networkType)) { ElMessage.error(t('user.apply.selectNetworkType')); return }
    if (!configForm.cpuId) { ElMessage.error(t('user.apply.pleaseSelectCpuSpec')); return }
    if (!configForm.memoryId) { ElMessage.error(t('user.apply.pleaseSelectMemorySpec')); return }
    if (!configForm.diskId) { ElMessage.error(t('user.apply.pleaseSelectDiskSpec')); return }
    if (!configForm.bandwidthId) { ElMessage.error(t('user.apply.pleaseSelectBandwidthSpec')); return }

    try {
      await formRef.value.validate()

      const selectedImage = availableImages.value.find(img => img.id === configForm.imageId)
      const selectedCpu = availableCpuSpecs.value.find(spec => spec.id === configForm.cpuId)
      const selectedMemory = availableMemorySpecs.value.find(spec => spec.id === configForm.memoryId)
      const selectedDisk = availableDiskSpecs.value.find(spec => spec.id === configForm.diskId)
      const selectedBandwidth = availableBandwidthSpecs.value.find(spec => spec.id === configForm.bandwidthId)
      if (!selectedDisk) {
        configForm.diskId = ''
        ElMessage.error(t('user.apply.selectDiskSpec'))
        return
      }

      const confirmMessage = `
        <div style="text-align: left; line-height: 2;">
          <p style="margin-bottom: 12px; color: #606266;">${t('user.apply.confirmDialogMessage')}</p>
          <div style="padding: 12px; background: var(--neutral-bg); border-radius: 4px;">
            <p><strong>${t('user.apply.confirmProvider')}:</strong> ${selectedProvider.value.name}</p>
            <p><strong>${t('user.apply.confirmInstanceType')}:</strong> ${configForm.type === 'container' ? t('user.apply.container') : t('user.apply.vm')}</p>
            <p><strong>${t('user.apply.networkMode')}:</strong> ${t(`user.apply.networkModes.${NETWORK_TYPE_KEYS[configForm.networkType]}`)}</p>
            <p><strong>${t('user.apply.confirmImage')}:</strong> ${selectedImage?.name || '-'}</p>
            <p><strong>${t('user.apply.confirmCpu')}:</strong> ${selectedCpu?.name || '-'}</p>
            <p><strong>${t('user.apply.confirmMemory')}:</strong> ${selectedMemory?.name || '-'}</p>
            <p><strong>${t('user.apply.confirmDisk')}:</strong> ${selectedDisk?.name || '-'}</p>
            <p><strong>${t('user.apply.confirmBandwidth')}:</strong> ${selectedBandwidth?.name || '-'}</p>
            ${configForm.description ? `<p><strong>${t('user.apply.confirmDescription')}:</strong> ${configForm.description}</p>` : ''}
          </div>
          <p style="margin-top: 12px; color: #E6A23C; font-size: 13px;">
            <i class="el-icon-warning" style="margin-right: 4px;"></i>${t('user.apply.confirmWarning')}
          </p>
        </div>
      `

      await ElMessageBox.confirm(confirmMessage, t('user.apply.confirmDialogTitle'), {
        confirmButtonText: t('user.apply.confirmSubmit'),
        cancelButtonText: t('user.apply.confirmCancel'),
        type: 'warning',
        dangerouslyUseHTMLString: true,
        distinguishCancelAndClose: true
      })

      submitting.value = true

      const response = await createInstance({
        providerId: selectedProvider.value.id,
        networkType: configForm.networkType,
        imageId: configForm.imageId,
        cpuId: configForm.cpuId,
        memoryId: configForm.memoryId,
        diskId: configForm.diskId,
        bandwidthId: configForm.bandwidthId,
        description: configForm.description,
        gpuEnabled: Boolean(configForm.gpuEnabled && selectedProvider.value?.gpuEnabled),
        gpuDeviceIds: buildGpuDeviceIds()
      })

      if (response.code === 200) {
        ElMessage.success(t('user.apply.instanceCreatedSuccess'))
        if (response.data && response.data.taskId) {
          ElMessage.info(t('user.apply.taskIdInfo', { taskId: response.data.taskId }))
        }
        window.setTimeout(() => { router.push('/user/tasks') }, 3000)
      } else {
        ElMessage.error(response.message || t('user.apply.createInstanceFailed'))
        submitting.value = false
      }
    } catch (error) {
      if (error === 'cancel' || error === 'close') return
      if (error !== false) {
        console.error('提交申请失败:', error)
        if (error.message && error.message.includes('timeout')) {
          ElMessage.error(t('user.apply.requestTimeout'))
          window.setTimeout(() => { router.push('/user/tasks') }, 3000)
        } else {
          ElMessage.error(errorMessage(error, t('user.apply.submitFailed')))
          submitting.value = false
        }
      } else {
        submitting.value = false
      }
    }
  }

  const submitRedemption = async () => {
    const code = redeemCodeInput.value.trim()
    if (!code) {
      ElMessage.warning(t('user.apply.redeemCodeRequired'))
      return
    }
    redeemSubmitting.value = true
    try {
      await redeemCode(code)
      ElMessage.success(t('user.apply.redeemCodeSuccess'))
      redeemCodeInput.value = ''
    } catch (e) {
      const errData = e?.response?.data
      const errMsg = errData?.details || errData?.message || e.message
      ElMessageBox.alert(errMsg, t('user.apply.redeemCodeError'), { type: 'error', confirmButtonText: t('user.apply.confirmCancel') })
    } finally {
      redeemSubmitting.value = false
    }
  }

  const resetForm = async () => {
    if (formRef.value) formRef.value.resetFields()
    Object.assign(configForm, {
      type: 'container',
      networkType: '',
      imageId: '',
      cpuId: '',
      memoryId: '',
      diskId: '',
      bandwidthId: '',
      description: '',
      gpuEnabled: false,
      gpuDeviceIds: ''
    })
    configForm.networkType = availableNetworkTypes.value[0] || ''
    selectedGpuIndices.value = []
    if (selectedProvider.value) await loadFilteredImages()
  }

  // ── GPU loading (cached results from backend) ──

  const resetGpuState = () => {
    gpuRequestSeq += 1
    configForm.gpuEnabled = false
    configForm.gpuDeviceIds = ''
    detectedGpus.value = []
    selectedGpuIndices.value = []
    gpuInfoMsg.value = ''
    gpuLoading.value = false
  }

  const loadProviderGPUs = async (providerId) => {
    const requestSeq = ++gpuRequestSeq
    if (!providerId) {
      detectedGpus.value = []
      gpuInfoMsg.value = ''
      return
    }
    gpuLoading.value = true
    gpuInfoMsg.value = ''
    try {
      const res = await getProviderGPUs(providerId)
      if (requestSeq !== gpuRequestSeq || selectedProvider.value?.id !== providerId) return
      if (res.code === 200 && res.data) {
        const gpus = res.data.gpus || []
        detectedGpus.value = gpus.map((g, idx) => ({
          ...g,
          index: g.index !== undefined ? g.index : idx,
          label: g.name || g.vendor || `GPU ${g.index !== undefined ? g.index : idx}`
        }))
        if (gpus.length === 0 && res.data.info) {
          gpuInfoMsg.value = res.data.info
        }
      }
    } catch (e) {
      if (requestSeq !== gpuRequestSeq) return
      console.error('获取GPU列表失败:', e)
      detectedGpus.value = []
      ElMessage.error(e?.message || t('user.apply.loadGPUsFailed'))
    } finally {
      if (requestSeq === gpuRequestSeq) gpuLoading.value = false
    }
  }

  // Auto-load GPU info when provider changes
  const selectAllGpus = () => {
    selectedGpuIndices.value = detectedGpus.value.map((_, i) => i)
  }
  const deselectAllGpus = () => {
    selectedGpuIndices.value = []
  }

  return {
    submitting,
    redeemCodeInput,
    redeemSubmitting,
    availableImages,
    instanceConfig,
    userLimits,
    configForm,
    availableNetworkTypes,
    formRef,
    configRules,
    availableCpuSpecs,
    selectedImageInfo,
    availableMemorySpecs,
    availableDiskSpecs,
    availableBandwidthSpecs,
    canSelectSpec,
    formatCpuSpecName,
    formatImageRequirements,
    loadUserLimits,
    loadInstanceConfig,
    loadFilteredImages,
    autoSelectFirstAvailableSpecs,
    onInstanceTypeChange,
    submitApplication,
    submitRedemption,
    resetForm,
    // GPU
    gpuLoading,
    detectedGpus,
    selectedGpuIndices,
    gpuInfoMsg,
    loadProviderGPUs,
    resetGpuState,
    selectAllGpus,
    deselectAllGpus
  }
}
