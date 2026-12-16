import { computed, ref } from 'vue'
import { PendingConnectionKeyError } from '../api/mySites'
import type { PendingConnectionKey } from '../types/mySites'

export function usePendingConnectionKey() {
  const pendingKey = ref<PendingConnectionKey>()
  const pastedKey = ref('')
  const pendingInput = computed(() => pendingKey.value && {
    ownGroupId: pendingKey.value.ownGroupId,
    tokenId: pendingKey.value.tokenId,
    key: pastedKey.value.trim(),
  })

  function bindingKeyInput(tokenId: string, groups: string[]) {
    if (pendingInput.value) return pendingInput.value
    const key = pastedKey.value.trim()
    const ownGroupId = groups[0]
    if (tokenId && key && ownGroupId && groups.length === 1) return { tokenId, ownGroupId, key }
  }

  function capturePendingKey(error?: unknown) {
    if (error instanceof PendingConnectionKeyError) {
      pendingKey.value = error.pendingKey
      return
    }
    pendingKey.value = undefined
    pastedKey.value = ''
  }

  return { pendingKey, pastedKey, pendingInput, bindingKeyInput, capturePendingKey }
}
