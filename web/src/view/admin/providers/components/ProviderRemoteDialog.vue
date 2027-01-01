<template>
  <el-dialog
    :model-value="visible"
    class="remote-terminal-dialog console-view-dialog"
    :fullscreen="viewMode === 'browser'"
    :close-on-press-escape="viewMode === 'normal'"
    :title="$t('admin.providers.remoteConnect') + ' - ' + (row?.name || '')"
    width="92%"
    top="3vh"
    destroy-on-close
    @update:model-value="$emit('update:visible', $event)"
    @closed="$emit('closed')"
  >
    <div class="remote-terminal-wrapper">
      <AdminProviderTerminal
        v-if="row && visible"
        :key="terminalKey"
        v-model:view-mode="viewMode"
        :provider-id="row.id"
        :provider-name="row.name"
        :provider-username="row.username || ''"
        :provider-auth-method="row.authMethod || ''"
        :connection-type="row.connectionType || 'ssh'"
        :agent-connected="(row.agentRuntimeStatus || row.agentStatus) === 'online'"
      />
    </div>
    <template #footer>
      <el-button @click="$emit('update:visible', false)">
        {{ $t('common.close') }}
      </el-button>
    </template>
  </el-dialog>
</template>

<script setup>
import { ref, watch } from 'vue'
import AdminProviderTerminal from '@/components/AdminProviderTerminal.vue'

const props = defineProps({
  visible: { type: Boolean, default: false },
  row: { type: Object, default: null },
  terminalKey: { type: Number, default: 0 }
})

defineEmits(['update:visible', 'closed'])

const viewMode = ref('normal')
watch(() => props.visible, () => { viewMode.value = 'normal' })
</script>

<style scoped>
.remote-terminal-wrapper {
  flex: 1;
  min-width: 0;
  height: 72vh;
  min-height: 520px;
}

:deep(.remote-terminal-dialog .el-dialog__body) {
  padding: 12px 16px;
}

@media (max-width: 768px) {
  .remote-terminal-wrapper {
    height: 62vh;
    min-height: 360px;
  }
}

.remote-terminal-dialog:is(.is-fullscreen, :fullscreen) .remote-terminal-wrapper {
  height: auto;
  min-height: 0;
}
</style>
