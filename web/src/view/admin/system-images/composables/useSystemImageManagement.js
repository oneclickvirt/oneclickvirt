import { ref, reactive, computed } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { useI18n } from 'vue-i18n'
import { systemImageApi } from '@/api/admin'
import { 
  getOperatingSystemsByCategory, 
  getDisplayName 
} from '@/utils/operating-systems'
import { isContainerOnlyProvider, isVMOnlyProvider } from '@/utils/providerTypes'

export function useSystemImageManagement() {
  const { t, locale } = useI18n()

  const loading = ref(false)
  const submitting = ref(false)
  const syncing = ref(false)
  const dialogVisible = ref(false)
  const selectedRows = ref([])
  const tableData = ref([])

  const searchForm = reactive({ search: '', providerType: '', instanceType: '', architecture: '', osType: '', status: '' })
  const pagination = reactive({ page: 1, pageSize: 10, total: 0 })

  const form = reactive({
    name: '', providerType: '', instanceType: '', architecture: '',
    url: '', checksum: '', size: null, description: '', descriptionZh: '', descriptionEn: '',
    osType: '', osVersion: '', tags: '',
    minMemoryMB: null, minDiskMB: null,
    imageImportTimeoutSeconds: 0, instanceInitTimeoutSeconds: 0, guestBootTimeoutSeconds: 0,
    useCdn: true
  })

  // Keep server diagnostics separate from the editable image and POST data.
  const originalImage = ref(null)
  const editBootWarning = computed(() => {
    const original = originalImage.value
    if (!original || !['url', 'providerType', 'architecture', 'instanceType'].every(key => form[key] === original[key])) return ''
    return original.bootWarning || ''
  })
  const formRef = ref()
  const isEdit = ref(false)
  const editId = ref(null)
  const groupedOperatingSystems = ref(getOperatingSystemsByCategory())

  const dialogTitle = computed(() => isEdit.value ? t('admin.systemImages.editImage') : t('admin.systemImages.addImage'))

  const rules = {
    name: [{ required: true, message: t('admin.systemImages.imageNameRequired'), trigger: 'blur' }],
    providerType: [{ required: true, message: t('admin.systemImages.providerTypeRequired'), trigger: 'change' }],
    instanceType: [{ required: true, message: t('admin.systemImages.instanceTypeRequired'), trigger: 'change' }],
    architecture: [{ required: true, message: t('admin.systemImages.architectureRequired'), trigger: 'change' }],
    url: [
      { required: true, message: t('admin.systemImages.urlRequired'), trigger: 'blur' },
      {
        trigger: 'blur',
        message: t('admin.systemImages.urlInvalid'),
        validator: (_, value) => {
          if (value?.startsWith('docker://')) {
            return ['docker', 'orbstack'].includes(form.providerType) && form.instanceType === 'container' &&
              /^docker:\/\/[a-z0-9][a-z0-9._-]*(?::\d+)?(?:\/[a-z0-9][a-z0-9._-]*)+(?::[a-z0-9_.-]+)?$/i.test(value)
          }
          try {
            return ['https:', 'http:', 'ftp:'].includes(new URL(value).protocol)
          } catch {
            return false
          }
        }
      }
    ],
    minMemoryMB: [
      { required: true, message: t('admin.systemImages.minMemoryRequired'), trigger: 'blur' },
      { type: 'number', min: 1, message: t('admin.systemImages.minMemoryInvalid'), trigger: 'blur' }
    ],
    minDiskMB: [
      { required: true, message: t('admin.systemImages.minDiskRequired'), trigger: 'blur' },
      { type: 'number', min: 1, message: t('admin.systemImages.minDiskInvalid'), trigger: 'blur' }
    ]
  }

  const fetchData = async () => {
    loading.value = true
    try {
      const params = { page: pagination.page, pageSize: pagination.pageSize, ...searchForm }
      const response = await systemImageApi.getList(params)
      if (response.code === 200) {
        tableData.value = response.data.list || []
        pagination.total = response.data.total || 0
      }
    } catch (error) {
      ElMessage.error(t('admin.systemImages.loadFailed') + ': ' + error.message)
    } finally { loading.value = false }
  }

  const handleSearch = () => { pagination.page = 1; fetchData() }
  const handleReset = () => { Object.assign(searchForm, { search: '', providerType: '', instanceType: '', architecture: '', osType: '', status: '' }); handleSearch() }
  const handleSync = async () => {
    try {
      const { value } = await ElMessageBox.prompt(t('admin.systemImages.syncPromptMessage'), t('admin.systemImages.syncPromptTitle'), {
        confirmButtonText: t('common.confirm'),
        cancelButtonText: t('common.cancel'),
        inputPlaceholder: t('admin.systemImages.syncUrlPlaceholder'),
        inputValue: '',
        type: 'warning',
        distinguishCancelAndClose: true
      })
      syncing.value = true
      const sourceUrl = String(value || '').trim()
      const response = await systemImageApi.sync(sourceUrl ? { sourceUrl } : {})
      const processed = response?.data?.processed ?? 0
      const desired = response?.data?.desired ?? 0
      ElMessage.success(t('admin.systemImages.syncSuccess', { processed, desired }))
      pagination.page = 1
      fetchData()
    } catch (error) {
      if (error !== 'cancel' && error?.action !== 'cancel' && error?.action !== 'close') {
        ElMessage.error(t('admin.systemImages.syncFailed') + ': ' + (error?.details || error?.message || error))
      }
    } finally {
      syncing.value = false
    }
  }
  const handleSelectionChange = (selection) => { selectedRows.value = selection }

  const handleCreate = () => { isEdit.value = false; editId.value = null; resetForm(); dialogVisible.value = true }

  const handleEdit = (row) => {
    isEdit.value = true; editId.value = row.id
    originalImage.value = row
    Object.assign(form, {
      name: row.name, providerType: row.providerType, instanceType: row.instanceType,
      architecture: row.architecture, url: row.url, checksum: row.checksum || '',
      size: row.size || null, description: row.description || '',
      descriptionZh: row.descriptionZh || '', descriptionEn: row.descriptionEn || '',
      osType: row.osType || '', osVersion: row.osVersion || '', tags: row.tags || '',
      minMemoryMB: row.minMemoryMB || null, minDiskMB: row.minDiskMB || null,
      imageImportTimeoutSeconds: row.imageImportTimeoutSeconds || 0,
      instanceInitTimeoutSeconds: row.instanceInitTimeoutSeconds || 0,
      guestBootTimeoutSeconds: row.guestBootTimeoutSeconds || 0,
      useCdn: row.useCdn !== undefined ? row.useCdn : true
    })
    dialogVisible.value = true
  }

  const handleSubmit = async () => {
    if (!formRef.value) return
    try {
      await formRef.value.validate()
      submitting.value = true
      const data = { ...form }
      // The API also returns generated guidance. Only persist explicit edits.
      if (isEdit.value) {
        for (const field of ['description', 'descriptionZh', 'descriptionEn']) {
          if (data[field] === (originalImage.value?.[field] || '')) delete data[field]
        }
      }
      if (isEdit.value) { await systemImageApi.update(editId.value, data); ElMessage.success(t('admin.systemImages.updateSuccess')) }
      else { await systemImageApi.create(data); ElMessage.success(t('admin.systemImages.createSuccess')) }
      dialogVisible.value = false; fetchData()
    } catch (error) { if (error.message) ElMessage.error(error.message || t('common.operationFailed')) }
    finally { submitting.value = false }
  }

  const handleDelete = async (row) => {
    try {
      await ElMessageBox.confirm(t('admin.systemImages.deleteConfirm', { name: row.name }), t('admin.systemImages.warning'), { confirmButtonText: t('common.confirm'), cancelButtonText: t('common.cancel'), type: 'warning' })
      await systemImageApi.delete(row.id); ElMessage.success(t('admin.systemImages.deleteSuccess')); fetchData()
    } catch (error) { if (error !== 'cancel') ElMessage.error(t('admin.systemImages.deleteFailed') + ': ' + error.message) }
  }

  const sourceHint = status => status === 'active' ? ' ' + t('admin.systemImages.exclusiveSource') : ''

  const handleToggleStatus = async (row) => {
    const newStatus = row.status === 'active' ? 'inactive' : 'active'
    const action = newStatus === 'active' ? t('admin.systemImages.activate') : t('common.disable')
    try {
      await ElMessageBox.confirm(t('admin.systemImages.toggleStatusConfirm', { action, name: row.name }) + sourceHint(newStatus), t('admin.systemImages.confirm'), { confirmButtonText: t('common.confirm'), cancelButtonText: t('common.cancel'), type: 'warning' })
      await systemImageApi.update(row.id, { status: newStatus }); ElMessage.success(t('admin.systemImages.toggleStatusSuccess', { action })); fetchData()
    } catch (error) { if (error !== 'cancel') ElMessage.error(t('admin.systemImages.toggleStatusFailed', { action }) + ': ' + error.message) }
  }

  const handleBatchDelete = async () => {
    try {
      await ElMessageBox.confirm(t('admin.systemImages.batchDeleteConfirm', { count: selectedRows.value.length }), t('admin.systemImages.warning'), { confirmButtonText: t('common.confirm'), cancelButtonText: t('common.cancel'), type: 'warning' })
      const ids = selectedRows.value.map(row => row.id)
      await systemImageApi.batchDelete({ ids }); ElMessage.success(t('admin.systemImages.batchDeleteSuccess')); selectedRows.value = []; fetchData()
    } catch (error) { if (error !== 'cancel') ElMessage.error(t('admin.systemImages.batchDeleteFailed') + ': ' + error.message) }
  }

  const handleBatchStatus = async (status) => {
    const action = status === 'active' ? t('admin.systemImages.activate') : t('common.disable')
    try {
      await ElMessageBox.confirm(t('admin.systemImages.batchStatusConfirm', { action, count: selectedRows.value.length }) + sourceHint(status), t('admin.systemImages.confirm'), { confirmButtonText: t('common.confirm'), cancelButtonText: t('common.cancel'), type: 'warning' })
      const ids = selectedRows.value.map(row => row.id)
      await systemImageApi.batchUpdateStatus({ ids, status }); ElMessage.success(t('admin.systemImages.batchStatusSuccess', { action })); selectedRows.value = []; fetchData()
    } catch (error) { if (error !== 'cancel') ElMessage.error(t('admin.systemImages.batchStatusFailed', { action }) + ': ' + error.message) }
  }

  const handleSizeChange = (size) => { pagination.pageSize = size; pagination.page = 1; fetchData() }
  const handleCurrentChange = (page) => { pagination.page = page; fetchData() }
  const handleDialogClose = () => { dialogVisible.value = false; resetForm() }

  const resetForm = () => {
    originalImage.value = null
    if (formRef.value) formRef.value.resetFields()
    Object.assign(form, {
      name: '', providerType: '', instanceType: '', architecture: '',
      url: '', checksum: '', size: null, description: '', descriptionZh: '', descriptionEn: '',
      osType: '', osVersion: '', tags: '',
      minMemoryMB: null, minDiskMB: null,
      imageImportTimeoutSeconds: 0, instanceInitTimeoutSeconds: 0, guestBootTimeoutSeconds: 0,
      useCdn: true
    })
  }

  const handleProviderTypeChange = () => {
    if (isContainerOnlyProvider(form.providerType) && form.instanceType === 'vm') form.instanceType = ''
    if (isVMOnlyProvider(form.providerType) && form.instanceType === 'container') form.instanceType = ''
  }

  const handleInstanceTypeChange = () => {}
  const handleOsTypeChange = () => { form.osVersion = '' }

  const getUrlHint = () => {
    if (!form.providerType || !form.instanceType) return ''
    if ((form.providerType === 'proxmox' || form.providerType === 'qemu') && form.instanceType === 'vm') return t('admin.systemImages.urlHintProxmoxVM')
    if (form.providerType === 'qemu' && form.instanceType === 'container') return t('admin.systemImages.urlHintQemuLxc')
    if (form.providerType === 'kubevirt' && form.instanceType === 'vm') return t('admin.systemImages.urlHintProxmoxVM')
    if (form.providerType === 'lxd' || form.providerType === 'incus') return t('admin.systemImages.urlHintLxdIncus')
    if ((isContainerOnlyProvider(form.providerType) || form.providerType === 'kubevirt') && form.instanceType === 'container') return t('admin.systemImages.urlHintContainerTarGz', { provider: form.providerType.charAt(0).toUpperCase() + form.providerType.slice(1) })
    return ''
  }

  const getProviderTypeName = (type) => {
    const names = {
      proxmox: 'ProxmoxVE',
      lxd: 'LXD',
      incus: 'Incus',
      docker: 'Docker',
      orbstack: 'Orbstack',
      podman: 'Podman',
      containerd: 'Containerd',
      qemu: 'QEMU/Libvirt',
      kubevirt: 'KubeVirt',
      vmware: 'VMware',
      virtualbox: 'VirtualBox',
      multipass: 'Multipass',
      vagrant: 'Vagrant'
    }
    return names[type] || type
  }

  const getProviderTypeColor = (type) => {
    const colors = {
      proxmox: 'primary',
      lxd: 'success',
      incus: 'warning',
      docker: 'info',
      orbstack: 'info',
      podman: 'info',
      containerd: 'info',
      qemu: 'danger',
      kubevirt: 'danger',
      vmware: 'danger',
      virtualbox: 'danger',
      multipass: 'danger',
      vagrant: 'danger'
    }
    return colors[type] || ''
  }

  const truncateUrl = (url) => { if (!url) return ''; return url.length > 50 ? url.substring(0, 50) + '...' : url }

  const formatFileSize = (bytes) => {
    if (!bytes || bytes === 0) return '-'
    const sizes = ['Bytes', 'KB', 'MB', 'GB', 'TB']
    const i = Math.floor(Math.log(bytes) / Math.log(1024))
    return Math.round(bytes / Math.pow(1024, i) * 100) / 100 + ' ' + sizes[i]
  }

  const formatDateTime = (dateTime) => {
    if (!dateTime) return '-'
    return new Date(dateTime).toLocaleString(locale.value)
  }

  return {
    loading, submitting, syncing, dialogVisible, selectedRows, tableData,
    searchForm, pagination, form, formRef, isEdit, editId, editBootWarning,
    groupedOperatingSystems, dialogTitle, rules,
    fetchData, handleSearch, handleReset, handleSync, handleSelectionChange,
    handleCreate, handleEdit, handleSubmit, handleDelete,
    handleToggleStatus, handleBatchDelete, handleBatchStatus,
    handleSizeChange, handleCurrentChange, handleDialogClose,
    handleProviderTypeChange, handleInstanceTypeChange, handleOsTypeChange,
    getUrlHint, getProviderTypeName, getProviderTypeColor,
    truncateUrl, formatFileSize, formatDateTime,
    getDisplayName,
    t
  }
}
