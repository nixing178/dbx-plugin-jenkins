<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { describeError, jenkinsApi } from "../api";
import { t } from "../i18n";
import type { JobSummary } from "../types";

const props = defineProps<{
  folder: string;
  view: string;
  existingNames: Set<string>;
}>();

const emit = defineEmits<{
  add: [jobs: JobSummary[]];
  cancel: [];
}>();

const loading = ref(true);
const error = ref("");
const allJobs = ref<JobSummary[]>([]);
const filter = ref("");
const selected = ref<Set<string>>(new Set());

onMounted(async () => {
  try {
    const result = await jenkinsApi.jobs(props.folder, props.view);
    // 文件夹不能收藏，且已收藏的不再列出。
    allJobs.value = (result.jobs ?? []).filter(
      (job) => !job.isFolder && !props.existingNames.has(job.fullName),
    );
  } catch (err) {
    error.value = describeError(err);
  } finally {
    loading.value = false;
  }
});

const visibleJobs = computed(() => {
  const needle = filter.value.trim().toLowerCase();
  if (!needle) return allJobs.value;
  return allJobs.value.filter((job) => job.fullName.toLowerCase().includes(needle));
});

const selectedJobs = computed(() => allJobs.value.filter((job) => selected.value.has(job.fullName)));

function toggle(fullName: string): void {
  const next = new Set(selected.value);
  if (next.has(fullName)) next.delete(fullName);
  else next.add(fullName);
  selected.value = next;
}

function confirm(): void {
  if (!selectedJobs.value.length) return;
  emit("add", selectedJobs.value);
}
</script>

<template>
  <div class="dialog-backdrop" @click.self="emit('cancel')">
    <div class="dialog" role="dialog" aria-modal="true">
      <header>
        <h2>{{ t("addFavorite") }}</h2>
        <button type="button" class="close" :aria-label="t('cancel')" @click="emit('cancel')">×</button>
      </header>

      <input
        v-model="filter"
        type="search"
        class="search"
        :placeholder="t('searchJobs')"
      />

      <p v-if="loading" class="hint">{{ t("loading") }}</p>
      <p v-else-if="error" class="hint error">{{ error }}</p>
      <p v-else-if="!visibleJobs.length" class="hint">{{ t("noJobsToPick") }}</p>

      <ul v-else class="choices">
        <li v-for="job in visibleJobs" :key="job.fullName">
          <label>
            <input
              type="checkbox"
              :checked="selected.has(job.fullName)"
              @change="toggle(job.fullName)"
            />
            <span>{{ job.fullName }}</span>
          </label>
        </li>
      </ul>

      <footer>
        <span class="count">{{ t("batchSelectedCount", { count: selectedJobs.length }) }}</span>
        <div class="buttons">
          <button type="button" class="ghost" @click="emit('cancel')">{{ t("cancel") }}</button>
          <button type="button" class="primary" :disabled="!selectedJobs.length" @click="confirm">
            {{ t("addFavorite") }}
          </button>
        </div>
      </footer>
    </div>
  </div>
</template>

<style scoped>
.dialog-backdrop {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, 0.45);
  display: grid;
  place-items: center;
  z-index: 100;
}

.dialog {
  width: min(460px, 90vw);
  max-height: 80vh;
  display: flex;
  flex-direction: column;
  background: var(--panel);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  padding: 16px;
  gap: 12px;
}

header {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

h2 {
  margin: 0;
  font-size: 16px;
}

.close {
  border: 0;
  background: transparent;
  color: var(--muted);
  font-size: 20px;
  cursor: pointer;
}

.search {
  width: 100%;
  padding: 8px 10px;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--panel-soft);
  color: var(--text);
  font-size: 13px;
}

.hint {
  color: var(--muted);
  font-size: 12px;
  margin: 8px 0;
}

.hint.error {
  color: var(--danger);
}

.choices {
  list-style: none;
  margin: 0;
  padding: 4px 0;
  overflow: auto;
  flex: 1;
  min-height: 80px;
}

.choices li {
  padding: 4px 2px;
}

.choices label {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  cursor: pointer;
}

footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.count {
  color: var(--muted);
  font-size: 12px;
}

.buttons {
  display: flex;
  gap: 8px;
}

.ghost,
.primary {
  padding: 7px 14px;
  border-radius: var(--radius-sm);
  font-size: 12px;
  cursor: pointer;
}

.ghost {
  border: 1px solid var(--border);
  background: transparent;
  color: var(--text);
}

.primary {
  border: 1px solid var(--accent);
  background: var(--accent);
  color: var(--panel);
  font-weight: 600;
}

.primary:disabled {
  opacity: 0.5;
  cursor: default;
}
</style>
