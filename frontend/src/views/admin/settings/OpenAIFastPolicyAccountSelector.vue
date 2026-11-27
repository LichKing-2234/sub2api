<template>
  <div ref="containerRef" class="relative">
    <div v-if="selectedAccountIds.length > 0" class="mb-2 flex flex-wrap gap-2">
      <span
        v-for="accountId in selectedAccountIds"
        :key="accountId"
        class="inline-flex max-w-full items-center gap-1.5 rounded-md bg-gray-100 px-2.5 py-1.5 text-xs text-gray-700 dark:bg-dark-600 dark:text-gray-200"
      >
        <span class="max-w-64 truncate font-medium" :title="selectedAccountLabel(accountId)">
          {{ selectedAccountLabel(accountId) }}
        </span>
        <span v-if="selectedAccounts[accountId]?.platform" class="shrink-0 text-gray-400">
          {{ selectedAccounts[accountId].platform }}
        </span>
        <span class="shrink-0 text-gray-400">#{{ accountId }}</span>
        <button
          type="button"
          class="shrink-0 rounded text-gray-400 hover:text-red-600 dark:hover:text-red-400"
          :aria-label="t('admin.settings.openaiFastPolicy.removeAccount')"
          :title="t('admin.settings.openaiFastPolicy.removeAccount')"
          @click="removeAccount(accountId)"
        >
          <Icon name="x" size="xs" :stroke-width="2" />
        </button>
      </span>
    </div>

    <div class="relative">
      <Icon
        name="search"
        size="sm"
        class="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-gray-400"
      />
      <input
        v-model="searchQuery"
        type="text"
        autocomplete="off"
        class="input input-sm w-full pl-9"
        :placeholder="t('admin.settings.openaiFastPolicy.accountSearchPlaceholder')"
        @input="debounceSearch"
        @focus="showDropdown = true"
      />
    </div>

    <div
      v-if="showDropdown && searchQuery.trim()"
      class="absolute z-50 mt-1 max-h-60 w-full overflow-auto rounded-lg border border-gray-200 bg-white shadow-lg dark:border-dark-600 dark:bg-dark-700"
    >
      <div v-if="searchLoading" class="px-4 py-3 text-sm text-gray-500 dark:text-gray-400">
        {{ t("common.loading") }}
      </div>
      <div
        v-else-if="availableResults.length === 0"
        class="px-4 py-3 text-sm text-gray-500 dark:text-gray-400"
      >
        {{ t("admin.settings.openaiFastPolicy.accountSearchEmpty") }}
      </div>
      <template v-else>
        <button
          v-for="account in availableResults"
          :key="account.id"
          type="button"
          class="flex w-full items-center justify-between gap-3 px-4 py-2 text-left text-sm hover:bg-gray-100 dark:hover:bg-dark-600"
          @click="selectAccount(account)"
        >
          <span class="min-w-0 truncate font-medium text-gray-900 dark:text-white">
            {{ account.name }}
          </span>
          <span class="shrink-0 text-xs text-gray-400">{{ account.platform }} #{{ account.id }}</span>
        </button>
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import { adminAPI } from "@/api/admin";
import Icon from "@/components/icons/Icon.vue";

interface SelectableAccount {
  id: number;
  name: string;
  platform: string;
}

const SEARCH_PAGE_SIZE = 20;

const props = defineProps<{
  modelValue: number[];
}>();

const emit = defineEmits<{
  "update:modelValue": [value: number[]];
}>();

const { t } = useI18n();
const containerRef = ref<HTMLElement | null>(null);
const searchQuery = ref("");
const searchResults = ref<SelectableAccount[]>([]);
const searchLoading = ref(false);
const showDropdown = ref(false);
const selectedAccounts = ref<Record<number, SelectableAccount>>({});
let searchTimer: ReturnType<typeof setTimeout> | null = null;
let searchSequence = 0;

const selectedAccountIds = computed(() =>
  Array.from(new Set(props.modelValue.filter((id) => Number.isInteger(id) && id > 0))),
);

const availableResults = computed(() => {
  const selected = new Set(selectedAccountIds.value);
  return searchResults.value.filter((account) => !selected.has(account.id));
});

function toSelectableAccount(account: { id: number; name: string; platform: string }): SelectableAccount {
  return { id: account.id, name: account.name, platform: account.platform };
}

function selectedAccountLabel(accountId: number): string {
  return selectedAccounts.value[accountId]?.name ||
    t("admin.settings.openaiFastPolicy.accountIdFallback", { id: accountId });
}

function clearPendingSearch(): void {
  if (searchTimer) {
    clearTimeout(searchTimer);
    searchTimer = null;
  }
  searchSequence += 1;
}

function debounceSearch(): void {
  clearPendingSearch();
  const query = searchQuery.value.trim();
  showDropdown.value = true;
  if (!query) {
    searchResults.value = [];
    searchLoading.value = false;
    return;
  }

  const sequence = searchSequence;
  searchTimer = setTimeout(async () => {
    searchLoading.value = true;
    try {
      const page = await adminAPI.accounts.list(1, SEARCH_PAGE_SIZE, { search: query, lite: "1" });
      if (sequence === searchSequence) {
        searchResults.value = (page.items || []).map(toSelectableAccount);
      }
    } catch {
      if (sequence === searchSequence) {
        searchResults.value = [];
      }
    } finally {
      if (sequence === searchSequence) {
        searchLoading.value = false;
      }
    }
  }, 300);
}

function selectAccount(account: SelectableAccount): void {
  selectedAccounts.value = { ...selectedAccounts.value, [account.id]: account };
  emit("update:modelValue", [...selectedAccountIds.value, account.id]);
  clearPendingSearch();
  searchQuery.value = "";
  searchResults.value = [];
  searchLoading.value = false;
  showDropdown.value = false;
}

function removeAccount(accountId: number): void {
  emit(
    "update:modelValue",
    selectedAccountIds.value.filter((id) => id !== accountId),
  );
}

async function hydrateSelectedAccounts(accountIds: number[]): Promise<void> {
  const missing = accountIds.filter((id) => !selectedAccounts.value[id]);
  if (missing.length === 0) return;

  const accounts = await Promise.all(
    missing.map(async (id) => {
      try {
        return toSelectableAccount(await adminAPI.accounts.getById(id));
      } catch {
        return null;
      }
    }),
  );

  const next = { ...selectedAccounts.value };
  for (const account of accounts) {
    if (account && props.modelValue.includes(account.id)) {
      next[account.id] = account;
    }
  }
  selectedAccounts.value = next;
}

function handleDocumentClick(event: MouseEvent): void {
  const target = event.target as Node | null;
  if (target && !containerRef.value?.contains(target)) {
    showDropdown.value = false;
  }
}

watch(
  selectedAccountIds,
  (accountIds) => {
    void hydrateSelectedAccounts(accountIds);
  },
  { immediate: true },
);

onMounted(() => {
  document.addEventListener("click", handleDocumentClick);
});

onUnmounted(() => {
  clearPendingSearch();
  document.removeEventListener("click", handleDocumentClick);
});
</script>
