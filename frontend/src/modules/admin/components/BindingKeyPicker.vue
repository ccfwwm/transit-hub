<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RefreshCw } from 'lucide-vue-next'
import { listUpstreamKeys } from '../api/mySites'
import type { UpstreamKeyItem } from '../types/mySites'

const props = defineProps<{ siteId: string; groupId: string; disabled: boolean }>()
const selected = defineModel<string>({ required: true })
const confirmed = defineModel<boolean>('confirmed', { required: true })
const { t, te } = useI18n()
const keys = ref<UpstreamKeyItem[]>([])
const loading = ref(false)
const error = ref('')
const choice = ref('')
const current = computed(() => keys.value.find(key => key.id === choice.value))
let generation = 0

watch(choice, () => { confirmed.value = false }, { flush: 'sync' })
watch([current, confirmed], ([key, verified]) => {
  selected.value = key && !key.unavailable && (!key.confirmGroup || verified) ? key.id : ''
}, { flush: 'sync' })

async function refresh() {
  const request = ++generation
  choice.value = ''
  selected.value = ''
  keys.value = []
  loading.value = true
  error.value = ''
  try {
    const rows = await listUpstreamKeys(props.siteId)
    if (generation !== request) return
    keys.value = rows.filter(key => key.groupId === props.groupId || key.confirmGroup)
      .sort((a, b) => Number(!!a.unavailable) - Number(!!b.unavailable))
  } catch (err) {
    if (generation !== request) return
    const message = err instanceof Error ? err.message : 'admin.upstream.errors.request'
    error.value = te(message) ? t(message) : message
  } finally {
    if (generation === request) loading.value = false
  }
}
watch(() => [props.siteId, props.groupId], refresh, { immediate: true })
</script>

<template>
  <div class="space-y-2 text-sm">
    <div class="flex items-center justify-between">
      <span class="font-medium">选择上游 Key</span>
      <button type="button" class="inline-flex items-center gap-1 text-primary disabled:opacity-50" :disabled="disabled || loading" @click="refresh">
        <RefreshCw class="h-3.5 w-3.5" :class="{ 'animate-spin': loading }" />刷新列表
      </button>
    </div>
    <p v-if="error" role="alert" class="text-warning">{{ error }}</p>
    <p v-else-if="loading" class="text-muted-foreground">正在读取上游 Key…</p>
    <template v-else>
      <p v-if="!keys.some(key => !key.unavailable)" class="text-muted-foreground">当前分组暂无可用 Key。请先在上游为该分组创建 Key，再刷新列表。</p>
      <div v-if="keys.length" class="max-h-44 space-y-1.5 overflow-auto">
        <label v-for="key in keys" :key="key.id" class="flex items-center gap-2 rounded-lg border px-3 py-2"
          :class="key.unavailable ? 'border-border/50 opacity-60' : choice === key.id ? 'border-primary bg-primary/10' : 'cursor-pointer border-border/60 hover:bg-surface'">
          <input v-model="choice" type="radio" name="binding-key" :value="key.id" :disabled="disabled || !!key.unavailable" class="shrink-0 accent-primary" />
          <span class="min-w-0 flex-1 break-all">{{ key.name || '未命名' }} <span class="text-xs text-muted-foreground">#{{ key.id }}</span></span>
          <span class="shrink-0 text-xs text-muted-foreground">{{ key.unavailable || (key.confirmGroup ? '分组预设' : '可用') }}</span>
        </label>
      </div>
      <label v-if="current?.confirmGroup" class="flex items-start gap-2 text-warning">
        <input v-model="confirmed" type="checkbox" :disabled="disabled" class="mt-1 shrink-0" />
        上游仅返回分组预设。我已在上游核对这把 Key 可用于「{{ groupId }}」。
      </label>
    </template>
  </div>
</template>
