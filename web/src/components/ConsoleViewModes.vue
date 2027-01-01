<template>
  <div
    ref="controls"
    class="console-view-modes"
    role="group"
    :aria-label="t('user.instanceDetail.consoleViewModes')"
  >
    <el-button
      size="small"
      :type="consoleViewMode === 'normal' ? 'primary' : 'default'"
      :aria-pressed="consoleViewMode === 'normal'"
      @click="setConsoleViewMode('normal')"
    >
      {{ t('user.instanceDetail.consoleViewNormal') }}
    </el-button>
    <el-button
      size="small"
      :type="consoleViewMode === 'browser' ? 'primary' : 'default'"
      :aria-pressed="consoleViewMode === 'browser'"
      @click="setConsoleViewMode('browser')"
    >
      {{ t('user.instanceDetail.consoleViewBrowser') }}
    </el-button>
    <el-button
      size="small"
      :type="consoleViewMode === 'screen' ? 'primary' : 'default'"
      :aria-pressed="consoleViewMode === 'screen'"
      @click="setConsoleViewMode(consoleViewMode === 'screen' ? 'normal' : 'screen')"
    >
      {{ consoleViewMode === 'screen' ? t('user.instanceDetail.consoleViewExitScreen') : t('user.instanceDetail.consoleViewScreen') }}
    </el-button>
  </div>
</template>

<script setup>
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ElMessage } from 'element-plus'

const props = defineProps({ visible: { type: Boolean, default: true } })
const consoleViewMode = defineModel({ type: String, default: 'normal' })
const { t } = useI18n()
const controls = ref(null)
let dialog = null

function isConsoleFullscreen() {
  return !!dialog && document.fullscreenElement === dialog
}

function handleConsoleEscape(event) {
  if (event.key !== 'Escape' || event.defaultPrevented || consoleViewMode.value === 'normal') return
  event.stopPropagation()
  void setConsoleViewMode('normal')
}

function handleConsoleFullscreenChange() {
  if (isConsoleFullscreen()) {
    consoleViewMode.value = 'screen'
  } else if (consoleViewMode.value === 'screen') {
    consoleViewMode.value = 'normal'
  }
}

async function setConsoleViewMode(mode) {
  if (mode === 'screen') {
    if (!dialog?.requestFullscreen || document.fullscreenEnabled === false) {
      ElMessage.warning(t('user.instanceDetail.consoleViewFullscreenUnavailable'))
      return
    }
    try {
      await dialog.requestFullscreen()
      handleConsoleFullscreenChange()
    } catch {
      ElMessage.error(t('user.instanceDetail.consoleViewFullscreenFailed'))
    }
    return
  }

  if (isConsoleFullscreen()) {
    try {
      await document.exitFullscreen()
    } catch {
      if (isConsoleFullscreen()) {
        ElMessage.error(t('user.instanceDetail.consoleViewFullscreenFailed'))
        return
      }
    }
  }
  if (dialog) consoleViewMode.value = mode
}

watch(() => props.visible, visible => {
  if (!visible) void setConsoleViewMode('normal')
})

onMounted(() => {
  // Keep the toolbar and the live session together in the browser's top layer.
  dialog = controls.value.closest('.console-view-dialog')
  dialog?.addEventListener('keydown', handleConsoleEscape)
  document.addEventListener('fullscreenchange', handleConsoleFullscreenChange)
})

onBeforeUnmount(() => {
  document.removeEventListener('fullscreenchange', handleConsoleFullscreenChange)
  dialog?.removeEventListener('keydown', handleConsoleEscape)
  // The browser also exits automatically if the dialog has already been detached.
  if (isConsoleFullscreen()) void document.exitFullscreen().catch(() => undefined)
  dialog = null
})
</script>

<style scoped>
.console-view-modes {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.console-view-modes .el-button {
  margin-left: 0;
}

:global(.console-view-dialog) {
  display: flex;
  flex-direction: column;
  max-height: 90vh;
  max-height: 90dvh;
}

:global(.console-view-dialog:is(.is-fullscreen, :fullscreen)) {
  max-height: none;
  /* Override the shared mobile dialog margins only for expanded consoles. */
  width: 100% !important;
  max-width: none !important;
  margin: 0 !important;
  height: 100vh;
  height: 100dvh;
}

:global(.console-view-dialog .el-dialog__body) {
  display: flex;
  flex: 1 1 auto;
  min-height: 0;
}
</style>
