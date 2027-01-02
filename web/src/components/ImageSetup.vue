<template>
  <span
    v-if="image"
    class="image-setup"
    :class="{ compact }"
    :title="compact ? [image.name, setup.description].filter(Boolean).join(' — ') : undefined"
  >
    <slot name="icon" />
    <span
      v-if="$slots.default"
      class="image-title"
    ><slot /></span>
    <el-tag
      v-if="!hideBadge"
      size="small"
      :type="setup.type"
    >
      {{ t('admin.systemImages.setup.' + setup.mode) }}
    </el-tag>
    <span
      v-if="!compact && setup.description"
      class="image-description"
    >{{ setup.description }}</span>
    <span
      v-if="$slots.requirements"
      class="image-requirements"
    ><slot name="requirements" /></span>
  </span>
</template>

<script setup>
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { imageSetup } from '@/utils/image-setup'

const props = defineProps({
  image: { type: Object, default: null },
  compact: Boolean,
  hideBadge: Boolean
})
const { locale, t } = useI18n()
const setup = computed(() => imageSetup(props.image, locale.value))
</script>

<style scoped>
.image-setup {
  display: flex;
  width: 100%;
  min-width: 0;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 6px;
  margin-top: 5px;
  line-height: 1.45;
  white-space: normal;
  overflow-wrap: anywhere;
}
.compact {
  margin: 0;
  height: 100%;
  max-width: min(640px, 80vw);
  flex-wrap: nowrap;
  white-space: nowrap;
}
.compact .image-title {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
}
.image-setup :deep(.el-tag) { flex-shrink: 0; }
.image-description,
.image-requirements {
  font-size: 12px;
  font-weight: normal;
  color: var(--el-text-color-regular);
}
.image-description { flex: 1 1 100%; }
.image-requirements { margin-left: auto; }
@media (max-width: 620px) {
  .image-requirements { display: none; }
}
</style>
