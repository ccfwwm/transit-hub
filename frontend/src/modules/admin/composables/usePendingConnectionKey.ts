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

  function capturePendingKey(error?: unknown) {
    pendingKey.value = error instanceof PendingConnectionKeyError ? error.pendingKey : undefined
    pastedKey.value = ''
  }

  return { pendingKey, pastedKey, pendingInput, capturePendingKey }
}
