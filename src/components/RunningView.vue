<script setup lang="ts">
import { t } from "../i18n";
import { formatDuration } from "../lib/format";
import {
  executorJobLabel,
  executorNodeLabel,
  executorProgress,
  executorState,
} from "../lib/executors";
import type { RefreshUi } from "../lib/refreshStatus";
import type { ExecutorInfo } from "../types";
import BuildProgressBar from "./BuildProgressBar.vue";
import RefreshBadge from "./RefreshBadge.vue";

defineProps<{
  rows: ExecutorInfo[];
  loading: boolean;
  refresh: RefreshUi;
}>();

const emit = defineEmits<{ open: [row: ExecutorInfo]; refresh: [] }>();

function nodeLabel(row: ExecutorInfo): string {
  return executorNodeLabel(row.node, t("builtInNode"));
}

function stateLabel(row: ExecutorInfo): string {
  switch (executorState(row)) {
    case "pending":
      return t("executorPending");
    case "building":
      return t("statusBuilding");
    case "settling":
      return t("executorSettling");
    default:
      return t("statusUnknown");
  }
}

/** 没有任务名的占位槽位点不动。 */
function openRow(row: ExecutorInfo): void {
  if (!row.jobName) return;
  emit("open", row);
}
</script>

<template>
  <section class="running-view">
    <header class="head">
      <div>
        <h1>{{ t("running") }}</h1>
        <p class="subtle">{{ t("runningCount", { count: rows.length }) }}</p>
      </div>
      <div class="head-actions">
        <RefreshBadge
          :mode="refresh.mode"
          :paused="refresh.paused"
          :in-flight="refresh.inFlight"
          :last-at="refresh.lastAt"
          :interval-ms="refresh.intervalMs"
        />
        <button
          type="button"
          class="ghost"
          :class="{ done: refresh.refreshed }"
          :disabled="refresh.refreshing"
          @click="emit('refresh')"
        >
          {{
            refresh.refreshing
              ? t("refreshing")
              : refresh.refreshed
                ? t("refreshed")
                : t("refresh")
          }}
        </button>
      </div>
    </header>

    <p v-if="loading" class="empty">{{ t("loading") }}</p>
    <p v-else-if="!rows.length" class="empty">{{ t("runningEmpty") }}</p>

    <table v-else class="table">
      <thead>
        <tr>
          <th>{{ t("jobs") }}</th>
          <th>{{ t("builds") }}</th>
          <th>{{ t("nodeName") }}</th>
          <th>{{ t("executorNo") }}</th>
          <th>{{ t("status") }}</th>
          <th>{{ t("progress") }}</th>
          <th>{{ t("duration") }}</th>
        </tr>
      </thead>
      <tbody>
        <tr
          v-for="row in rows"
          :key="`${row.node}-${row.index}`"
          :class="{ clickable: !!row.jobName }"
          @click="openRow(row)"
        >
          <td class="job">{{ row.jobName || "—" }}</td>
          <td class="build">{{ executorJobLabel(row) || "—" }}</td>
          <td class="node">{{ nodeLabel(row) }}</td>
          <td class="index">#{{ row.index }}</td>
          <td>
            <span class="state" :data-state="executorState(row)">
              {{ stateLabel(row) }}
            </span>
          </td>
          <td class="progress-cell">
            <BuildProgressBar :progress="executorProgress(row)" />
          </td>
          <td class="duration">{{ formatDuration(row.duration) }}</td>
        </tr>
      </tbody>
    </table>
  </section>
</template>

<style scoped>
.running-view {
  flex: 1;
  min-width: 0;
  overflow: auto;
  padding: 20px;
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
}

.head-actions {
  display: flex;
  align-items: center;
  gap: 12px;
  flex: none;
}

h1 {
  margin: 0;
  font-size: 20px;
}

.subtle {
  margin: 5px 0 0;
  color: var(--muted);
  font-size: 12px;
}

.ghost {
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  padding: 7px 12px;
  background: transparent;
  color: var(--text);
  font-size: 12px;
  font-weight: 600;
}

.ghost:hover {
  border-color: var(--accent);
  color: var(--accent);
}

.ghost:disabled {
  opacity: 0.55;
  cursor: default;
  border-color: var(--border);
  color: var(--muted);
}

.ghost.done {
  border-color: var(--success);
  color: var(--success);
}

.empty {
  color: var(--muted);
  font-size: 13px;
}

.table {
  width: 100%;
  border-collapse: collapse;
  font-size: 12px;
  background: var(--panel);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  overflow: hidden;
}

.table th {
  text-align: left;
  color: var(--muted);
  font-weight: 600;
  padding: 10px 12px;
  border-bottom: 1px solid var(--border);
  background: var(--panel-soft);
}

.table td {
  padding: 10px 12px;
  border-bottom: 1px solid var(--border);
  vertical-align: middle;
}

.table tbody tr:last-child td {
  border-bottom: 0;
}

.table tbody tr.clickable {
  cursor: pointer;
}

.table tbody tr.clickable:hover {
  background: var(--panel-soft);
}

.job {
  font-weight: 600;
  max-width: 320px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.build,
.index,
.duration {
  color: var(--muted);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.node {
  font-weight: 600;
}

.state {
  padding: 2px 8px;
  border-radius: 999px;
  background: var(--panel-soft);
  color: var(--text);
  font-size: 10px;
  font-weight: 700;
}

.state[data-state="building"] {
  background: var(--accent-soft);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--accent) 35%, transparent);
}

.state[data-state="pending"] {
  background: color-mix(in srgb, var(--warning) 16%, transparent);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--warning) 40%, transparent);
}

.progress-cell {
  width: 132px;
}
</style>
