<template>
  <div ref="containerRef" class="relative">
    <button
      type="button"
      class="btn btn-secondary flex w-full max-w-full items-center justify-center gap-1.5 sm:w-auto"
      :class="selectedCount > 0 ? 'text-primary-600 dark:text-primary-400' : ''"
      :title="buttonLabel"
      :aria-expanded="open"
      data-testid="account-group-filter-toggle"
      @click="toggle"
    >
      <Icon name="users" size="sm" class="shrink-0" />
      <span class="min-w-0 truncate">{{ buttonLabel }}</span>
      <Icon name="chevronDown" size="xs" :class="['shrink-0 transition-transform', open && 'rotate-180']" />
    </button>

    <div
      v-if="open"
      class="absolute left-0 z-50 mt-2 w-72 rounded-lg border border-gray-200 bg-white p-3 shadow-lg dark:border-dark-600 dark:bg-dark-800"
      data-testid="account-group-filter-panel"
    >
      <div class="flex items-center justify-between gap-2">
        <p class="text-sm font-medium text-gray-900 dark:text-white">
          {{ t('admin.accounts.groupFilter.title') }}
        </p>
        <button
          type="button"
          class="text-xs font-medium text-primary-600 hover:underline dark:text-primary-400"
          data-testid="account-group-filter-clear"
          @click="clear"
        >
          {{ t('admin.accounts.groupFilter.clear') }}
        </button>
      </div>

      <input
        v-model="search"
        type="text"
        class="input input-sm mt-2 w-full"
        :placeholder="t('common.searchPlaceholder')"
        data-testid="account-group-filter-search"
      />

      <div class="mt-2 max-h-64 space-y-0.5 overflow-y-auto">
        <label
          v-for="option in filteredOptions"
          :key="option.value"
          class="flex cursor-pointer items-center gap-2 rounded px-2 py-1.5 text-sm hover:bg-gray-100 dark:hover:bg-dark-700"
        >
          <input
            type="checkbox"
            class="h-3.5 w-3.5 shrink-0 rounded border-gray-300 text-primary-500 focus:ring-primary-500 dark:border-dark-500"
            :checked="draft.includes(option.value)"
            :data-testid="`account-group-filter-option-${option.value}`"
            @change="toggleValue(option.value, ($event.target as HTMLInputElement).checked)"
          />
          <span class="min-w-0 flex-1 truncate text-gray-700 dark:text-gray-200">{{ option.label }}</span>
          <span v-if="option.count != null" class="shrink-0 text-xs text-gray-400">{{ option.count }}</span>
        </label>
        <p v-if="filteredOptions.length === 0" class="px-2 py-3 text-center text-sm text-gray-500 dark:text-gray-400">
          {{ t('common.noGroupsAvailable') }}
        </p>
      </div>

      <div class="mt-3 flex justify-end">
        <button type="button" class="btn btn-primary btn-sm" data-testid="account-group-filter-apply" @click="apply">
          {{ t('admin.accounts.groupFilter.apply') }}
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import type { AdminGroup } from '@/types'

const props = defineProps<{ value: string; groups?: AdminGroup[] }>()
// apply carries the new filter value; change fires once per user action so the
// parent can reload, matching the other filter controls.
const emit = defineEmits<{ apply: [value: string]; change: [] }>()
const { t } = useI18n()

const containerRef = ref<HTMLElement | null>(null)
const open = ref(false)
const search = ref('')
const draft = ref<string[]>([])

const splitValues = (value: string): string[] =>
  value.split(',').map(part => part.trim()).filter(Boolean)

const selectedCount = computed(() => splitValues(props.value).length)

// The legacy single group and the "all groups" empty value keep their labels;
// a multi-selection shows the number of selected groups.
const buttonLabel = computed(() => {
  if (selectedCount.value === 0) return t('admin.accounts.allGroups')
  if (selectedCount.value === 1) {
    const selected = splitValues(props.value)[0]
    if (selected === 'ungrouped') return t('admin.accounts.ungroupedGroup')
    const group = props.groups?.find(item => String(item.id) === selected)
    return group?.name ?? t('admin.accounts.allGroups')
  }
  return t('admin.accounts.groupFilter.selected', { count: selectedCount.value })
})

const options = computed(() => [
  { value: 'ungrouped', label: t('admin.accounts.ungroupedGroup'), count: null as number | null },
  ...(props.groups || []).map(group => ({ value: String(group.id), label: group.name, count: group.account_count ?? null })),
])

const filteredOptions = computed(() => {
  const query = search.value.trim().toLowerCase()
  if (!query) return options.value
  return options.value.filter(option => option.label.toLowerCase().includes(query))
})

const toggle = () => {
  if (!open.value) draft.value = splitValues(props.value)
  open.value = !open.value
}

const toggleValue = (value: string, checked: boolean) => {
  draft.value = checked
    ? [...new Set([...draft.value, value])]
    : draft.value.filter(item => item !== value)
}

const apply = () => {
  emit('apply', draft.value.join(','))
  emit('change')
  open.value = false
}

const clear = () => {
  draft.value = []
  emit('apply', '')
  emit('change')
  open.value = false
}

const handleDocumentClick = (event: MouseEvent) => {
  const target = event.target as Node | null
  if (open.value && target && !containerRef.value?.contains(target)) open.value = false
}

onMounted(() => document.addEventListener('click', handleDocumentClick))
onUnmounted(() => document.removeEventListener('click', handleDocumentClick))
</script>