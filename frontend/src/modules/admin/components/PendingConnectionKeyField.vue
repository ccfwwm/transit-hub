<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { PendingConnectionKey } from '../types/mySites'

defineProps<{ pending: PendingConnectionKey; disabled: boolean }>()
const key = defineModel<string>({ required: true })
const { t } = useI18n()
</script>

<template>
  <label class="block space-y-2 rounded-lg border border-border/50 bg-surface px-4 py-3 text-sm">
    <span class="block font-medium">{{ t('admin.mySites.pendingKey.label') }}</span>
    <span class="block break-all text-muted-foreground">
      {{ t('admin.mySites.pendingKey.instructions', { id: pending.tokenId, name: pending.tokenName }) }}
    </span>
    <input
      v-model="key"
      type="password"
      autocomplete="off"
      spellcheck="false"
      maxlength="260"
      :disabled="disabled"
      class="h-9 w-full rounded-lg border border-border/50 bg-background px-3"
    />
  </label>
</template>
