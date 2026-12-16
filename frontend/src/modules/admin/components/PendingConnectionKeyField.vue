<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { PendingConnectionKey } from '../types/mySites'

defineProps<{ pending?: PendingConnectionKey; disabled: boolean }>()
const key = defineModel<string>({ required: true })
const { t } = useI18n()
</script>

<template>
  <label class="block space-y-2 rounded-lg border border-border/50 bg-surface px-4 py-3 text-sm">
    <span class="block font-medium">{{ pending ? t('admin.mySites.pendingKey.label') : '填写完整 Key（选填）' }}</span>
    <span v-if="pending" class="block break-all text-muted-foreground">
      {{ t('admin.mySites.pendingKey.instructions', { id: pending.tokenId, name: pending.tokenName }) }}
    </span>
    <span v-else class="block text-muted-foreground">上游限制读取或只显示部分 Key 时，在这里粘贴所选 Key 的完整值。留空则自动读取。</span>
    <span v-if="pending?.apiUrl" class="block break-all text-muted-foreground">
      {{ t('admin.mySites.pendingKey.apiAddress', { url: pending.apiUrl }) }}
    </span>
    <span v-if="pending?.reason" class="block text-destructive">
      <template v-if="pending.httpStatus === 401">{{ t('admin.mySites.errors.pastedKeyInvalid') }}</template>
      <template v-else-if="pending.httpStatus === 403">{{ t('admin.mySites.errors.pastedKeyForbidden') }}</template>
      <template v-else>{{ t(pending.reason) }}</template>
      <span v-if="pending.httpStatus">（HTTP {{ pending.httpStatus }}）</span>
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
