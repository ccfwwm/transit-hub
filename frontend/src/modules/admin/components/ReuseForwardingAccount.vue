<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Button } from '@/components/ui/button'
import { getMySiteMappingOptions, listRealConnections, updateRealConnectionGroups } from '../api/mySites'
import type { MySiteMappingOwnGroupOption, RealConnection } from '../types/mySites'

const props = defineProps<{ connectionId: string; fixed?: boolean; disabled?: boolean }>()
const emit = defineEmits<{ reused: [connection: RealConnection] }>()
const { t, te } = useI18n()
const dialog = ref<HTMLDialogElement>()
const busy = ref(false)
const error = ref('')
const accounts = ref<RealConnection[]>([])
const groups = ref<MySiteMappingOwnGroupOption[]>([])
const labels = ref(new Map<string, string>())
const selected = ref('')
const targets = ref<string[]>([])
const search = ref('')
const account = computed(() => accounts.value.find(item => item.id === selected.value))
const visibleGroups = computed(() => {
  const query = search.value.trim().toLowerCase()
  return groups.value.filter(group => [group.groupName, group.platform, group.id].join(' ').toLowerCase().includes(query))
})

function showError(err: unknown) {
  const message = err instanceof Error ? err.message : 'admin.upstream.errors.request'
  error.value = te(message) ? t(message) : message
}

async function open() {
  if (busy.value || props.disabled) return
  busy.value = true
  targets.value = []
  accounts.value = []
  search.value = ''
  error.value = ''
  dialog.value?.showModal()
  try {
    const [rows, options] = await Promise.all([listRealConnections(), getMySiteMappingOptions()])
    const current = rows.find(row => row.id === props.connectionId)
    if (options.platform !== 'sub2api' || !current?.adminAccountId || !current.upstreamKeyId) {
      throw new Error('请选择已绑定的 Sub2API 转发账号')
    }
    const connections = rows.filter(row => row.upstreamSiteId === current.upstreamSiteId && row.upstreamGroupId === current.upstreamGroupId)
    const occupied = new Set(connections.flatMap(row => row.ownGroupIds ?? []))
    labels.value = new Map(options.ownGroups.map(group => [group.id, group.groupName]))
    groups.value = options.ownGroups.filter(group => group.status !== 'inactive' && !occupied.has(group.id))
    accounts.value = props.fixed ? [current] : connections.filter(row => row.adminAccountId && row.upstreamKeyId)
    selected.value = current.id
  } catch (err) {
    showError(err)
  } finally {
    busy.value = false
  }
}

async function submit() {
  const current = account.value
  if (busy.value || !current || !targets.value.length || targets.value.length > 30) return
  busy.value = true
  error.value = ''
  try {
    const result = await updateRealConnectionGroups(current.id, {
      connectionId: current.id, ownGroupIds: targets.value, reuseAccount: true,
    })
    dialog.value?.close()
    emit('reused', { ...current, ownGroupIds: result.ownGroupIds })
  } catch (err) {
    showError(err)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Button type="button" size="sm" variant="secondary" :disabled="disabled || busy" @click="open">复用已有转发账号</Button>
  <Teleport to="body">
    <dialog ref="dialog" aria-label="复用已有转发账号" class="m-auto max-h-[90dvh] w-[min(32rem,94vw)] overflow-auto rounded-xl border border-border bg-background p-5 text-sm text-foreground shadow-xl backdrop:bg-black/50"
      @cancel="busy && $event.preventDefault()" @keydown.esc.stop>
      <h3 class="text-base font-semibold">复用已有转发账号</h3>
      <p class="mt-1 text-muted-foreground">新分组共用该账号的 Key、模型映射和调度状态。已暂停的账号仍会暂停。</p>
      <p v-if="busy && !account" role="status" class="mt-4">正在读取已有对接…</p>
      <template v-if="account">
        <label class="mt-4 block font-medium">转发账号
          <select v-model="selected" :disabled="busy || accounts.length === 1" class="mt-1 block h-10 w-full rounded-lg border border-border bg-surface px-2 font-normal" @change="targets = []; error = ''">
            <option v-for="row in accounts" :key="row.id" :value="row.id">
              {{ row.adminAccountName || '转发账号' }} #{{ row.adminAccountId }} · Key #{{ row.upstreamKeyId }}
            </option>
          </select>
        </label>
        <p class="mt-2 break-words text-xs text-muted-foreground">已关联 {{ (account.ownGroupIds ?? []).map(id => labels.get(id) || '#' + id).join(' / ') || '暂无分组' }}</p>
        <div class="mt-4 flex items-center justify-between gap-2">
          <span class="font-medium">追加自有分组</span>
          <span class="text-xs text-muted-foreground">已选 {{ targets.length }} / 30</span>
        </div>
        <input v-if="groups.length" v-model="search" :disabled="busy" type="search" aria-label="搜索自有分组" placeholder="搜索分组名称、平台或 ID" class="mt-2 h-9 w-full rounded-lg border border-border bg-surface px-3" />
        <div class="mt-2 max-h-[35dvh] space-y-1 overflow-y-auto">
          <label v-for="group in visibleGroups" :key="group.id" class="flex cursor-pointer items-center gap-2 rounded-lg px-2 py-2 hover:bg-surface">
            <input v-model="targets" type="checkbox" class="accent-primary" :value="group.id" :disabled="busy || (targets.length >= 30 && !targets.includes(group.id))" />
            <span class="min-w-0 flex-1 break-words">{{ group.groupName }}</span>
            <span class="text-xs text-muted-foreground">{{ group.platform }} #{{ group.id }}</span>
          </label>
          <p v-if="!visibleGroups.length" class="text-muted-foreground">{{ groups.length ? '没有匹配的分组' : '所有可用的自有分组均已绑定。' }}</p>
        </div>
      </template>
      <p v-if="error" class="mt-3 text-warning" role="alert">{{ error }}</p>
      <div class="mt-5 flex justify-end gap-2">
        <Button type="button" variant="secondary" :disabled="busy" @click="dialog?.close()">取消</Button>
        <Button type="button" :disabled="busy || !targets.length" @click="submit">{{ busy && account ? '正在追加…' : '确认追加分组' }}</Button>
      </div>
    </dialog>
  </Teleport>
</template>
