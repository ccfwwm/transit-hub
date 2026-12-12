import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { getForwardingModelSettings, listBindingModels, syncForwardingModels, updateForwardingModelSettings } from '../api/mySites'
import type { ForwardingModelSettings, ForwardingModelSync } from '../api/mySites'

export function useForwardingModelSelection(
  binding: () => { connectionId: string; siteId: string; groupId: string } | undefined,
  reportedModels: () => string[],
) {
  const { t, te } = useI18n()
  const settings = ref<ForwardingModelSettings>()
  const catalog = ref<string[]>([])
  const loading = ref(false)
  const saving = ref(false)
  const syncing = ref(false)
  const syncResult = ref<ForwardingModelSync>()
  const error = ref('')
  const warning = ref('')
  const saved = ref(false)
  const edits = ref(new Map<string, boolean>())
  const unrestricted = ref(false)
  const reload = ref(0)
  const isMedia = computed(() => settings.value?.mediaModels !== undefined)
  const models = computed(() => {
    const current = settings.value
    if (!current) return new Set<string>()
    if (current.mediaModels) return new Set(current.mediaModels)
    return new Set([...reportedModels(), ...catalog.value, ...current.models, ...edits.value.keys()])
  })
  const allowed = computed(() => new Set(settings.value?.models))
  const initiallySelected = (model: string) => unrestricted.value || !settings.value?.enabled || allowed.value.has(model)
  const isSelected = (model: string) => models.value.has(model) && (edits.value.get(model) ?? initiallySelected(model))
  const selected = computed(() => [...models.value].filter(isSelected))
  const changed = computed(() => unrestricted.value || edits.value.size > 0)
  const restrict = computed(() => isMedia.value || edits.value.size > 0 || (!!settings.value?.enabled && !unrestricted.value))

  function errorMessage(err: unknown) {
    const message = err instanceof Error ? err.message : 'admin.mySites.errors.request'
    return te(message) ? t(message) : message
  }

  let revision = 0
  watch([binding, reload], async ([scope], _, onCleanup) => {
    const request = ++revision
    const controller = new AbortController()
    onCleanup(() => {
      revision++
      controller.abort()
    })
    settings.value = undefined
    catalog.value = []
    edits.value = new Map()
    unrestricted.value = false
    saving.value = false
    syncing.value = false
    syncResult.value = undefined
    saved.value = false
    error.value = ''
    warning.value = ''
    loading.value = !!scope
    if (!scope) return
    try {
      const current = await getForwardingModelSettings(scope.connectionId, controller.signal)
      if (request !== revision) return
      if (!current.mediaModels) {
        try {
          const result = await listBindingModels(scope, controller.signal)
          if (request !== revision) return
          catalog.value = result.items
          warning.value = result.warning || ''
        } catch {
          if (request !== revision) return
          warning.value = t('admin.modelSettings.catalogUnavailable')
        }
      }
      settings.value = current
    } catch (err) {
      if (request === revision) error.value = errorMessage(err)
    } finally {
      if (request === revision) loading.value = false
    }
  }, { immediate: true })

  function setSelected(model: string, value: boolean) {
    if (value === initiallySelected(model)) edits.value.delete(model)
    else edits.value.set(model, value)
  }

  function selectAll() {
    for (const model of models.value) setSelected(model, true)
  }

  function invert() {
    for (const model of [...models.value]) setSelected(model, !isSelected(model))
  }

  function addModel(model: string) {
    catalog.value = [...catalog.value, model]
    setSelected(model, true)
  }

  function removeRestriction() {
    unrestricted.value = true
    edits.value.clear()
  }

  async function save() {
    const scope = binding()
    if (!scope || !settings.value || !changed.value || saving.value || syncing.value) return
    if (!isMedia.value && restrict.value && !selected.value.length) return
    const request = revision
    const enabled = restrict.value
    saving.value = true
    error.value = ''
    saved.value = false
    syncResult.value = undefined
    try {
      const result = await updateForwardingModelSettings(scope.connectionId, {
        enabled, models: enabled ? selected.value : [],
      })
      if (request !== revision) return
      settings.value = result
      edits.value.clear()
      unrestricted.value = false
      saved.value = true
    } catch (err) {
      if (request === revision) error.value = errorMessage(err)
    } finally {
      if (request === revision) saving.value = false
    }
  }

  async function sync() {
    const scope = binding()
    if (!scope || !settings.value || changed.value || saving.value || syncing.value) return
    const request = revision
    syncing.value = true
    error.value = ''
    syncResult.value = undefined
    saved.value = false
    try {
      const result = await syncForwardingModels(scope.connectionId)
      if (request !== revision) return
      settings.value = result
      syncResult.value = result
      warning.value = ''
    } catch (err) {
      if (request === revision) error.value = errorMessage(err)
    } finally {
      if (request === revision) syncing.value = false
    }
  }

  return {
    settings, models, loading, saving, syncing, syncResult, saved, error, warning, isMedia, isSelected, selected, changed, restrict,
    setSelected, selectAll, invert, addModel, removeRestriction, save, sync, retry: () => reload.value++,
  }
}
