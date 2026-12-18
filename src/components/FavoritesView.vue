<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from "vue";
import { t } from "../i18n";
import {
  filterFavoriteGroups,
  groupFavorites,
  parseDropTarget,
  resolveDrop,
  type DragSource,
  type FavoriteGroup,
  type ResolvedDrop,
} from "../lib/favorites";
import type { Favorite } from "../types";

const props = defineProps<{
  favorites: Favorite[];
  loading: boolean;
  readOnly: boolean;
  /** 折叠的分组（按 view 名）；由 App 持有，切换侧栏菜单不丢失。 */
  collapsed: Set<string>;
}>();

const emit = defineEmits<{
  open: [favorite: Favorite];
  remove: [favorite: Favorite];
  build: [favorite: Favorite];
  add: [];
  refresh: [];
  /** 组内拖拽：groupIndex 内 from → to。 */
  moveItem: [groupIndex: number, from: number, to: number];
  /** 组拖拽：from 组 → to 位置。 */
  moveGroup: [from: number, to: number];
  /** 切换分组折叠（按 view 名）。 */
  toggleCollapse: [view: string];
}>();

/** 搜索关键字：只按任务 fullName 模糊匹配。 */
const filter = ref("");

const groups = computed<FavoriteGroup[]>(() =>
  filterFavoriteGroups(groupFavorites(props.favorites), filter.value),
);

function groupLabel(group: FavoriteGroup): string {
  return group.view || t("rootFolder");
}

/** 搜索时强制展开匹配的组，让用户看到结果；无搜索时按折叠状态。 */
function isExpanded(group: FavoriteGroup): boolean {
  if (filter.value.trim()) return true;
  return !props.collapsed.has(group.view);
}

/** 点组头空白处切换折叠；⋮⋮ 把手的 click 会被 .stop 拦下，不会走到这里。 */
function toggleGroup(group: FavoriteGroup): void {
  emit("toggleCollapse", group.view);
}

/** 组头折叠箭头的可访问名称。 */
function collapseLabel(group: FavoriteGroup): string {
  return isExpanded(group) ? t("collapseGroup") : t("expandGroup");
}

/* ── 拖拽：用 pointer events 自实现，绕开 webview 对原生 HTML5 DnD 的限制 ──
   原生 dragstart 会被行内的 <button> 吞掉，且嵌入式 webview 对 drop 支持不稳；
   pointer events 直接读坐标命中 data-fav-drop 元素，任何宿主都可靠。 */

/** 超过该位移(px)才算拖拽，避免点把手误触。 */
const DRAG_THRESHOLD = 5;

const dragging = ref<DragSource | null>(null);
const dropTarget = ref<string>("");

let startX = 0;
let startY = 0;
let dragActive = false;
let pointerId = -1;
/** 触发拖拽的把手元素：捕获指针，保证移出后仍收到 move/up。 */
let captureEl: HTMLElement | null = null;

function onPointerDown(event: PointerEvent, source: DragSource): void {
  if (event.button !== 0) return;
  startX = event.clientX;
  startY = event.clientY;
  dragActive = false;
  dragging.value = source;
  pointerId = event.pointerId;
  captureEl = event.currentTarget as HTMLElement;
  captureEl.setPointerCapture?.(pointerId);
  window.addEventListener("pointermove", onPointerMove);
  window.addEventListener("pointerup", onPointerUp);
  window.addEventListener("pointercancel", onPointerCancel);
}

/** 根据坐标找到最近的可放置元素，返回其 data-fav-drop 原文。 */
function dropAt(x: number, y: number): string {
  const el = document.elementFromPoint(x, y) as HTMLElement | null;
  const dropEl = el?.closest<HTMLElement>("[data-fav-drop]");
  return dropEl?.dataset.favDrop ?? "";
}

/** 当前 source + 落点元素是否构成有效移动。 */
function resolveAt(raw: string): ResolvedDrop | null {
  if (!dragging.value) return null;
  const target = parseDropTarget(raw);
  return target ? resolveDrop(dragging.value, target) : null;
}

function onPointerMove(event: PointerEvent): void {
  if (!dragging.value) return;
  if (!dragActive) {
    if (Math.hypot(event.clientX - startX, event.clientY - startY) < DRAG_THRESHOLD) return;
    dragActive = true;
  }
  const raw = dropAt(event.clientX, event.clientY);
  dropTarget.value = resolveAt(raw) ? raw : "";
}

function cleanup(): void {
  window.removeEventListener("pointermove", onPointerMove);
  window.removeEventListener("pointerup", onPointerUp);
  window.removeEventListener("pointercancel", onPointerCancel);
  if (captureEl && pointerId >= 0 && captureEl.hasPointerCapture?.(pointerId)) {
    captureEl.releasePointerCapture?.(pointerId);
  }
  captureEl = null;
  pointerId = -1;
  dragging.value = null;
  dropTarget.value = "";
  dragActive = false;
}

function onPointerUp(event: PointerEvent): void {
  if (!dragging.value) return;
  if (dragActive) {
    const raw = dropAt(event.clientX, event.clientY);
    const resolved = resolveAt(raw);
    if (resolved?.kind === "group") {
      emit("moveGroup", resolved.from, resolved.to);
    } else if (resolved?.kind === "item") {
      emit("moveItem", resolved.groupIndex, resolved.from, resolved.to);
    }
  }
  cleanup();
}

function onPointerCancel(): void {
  cleanup();
}

onBeforeUnmount(cleanup);

function isGroupDragging(index: number): boolean {
  return dragging.value?.kind === "group" && dragging.value.index === index;
}

function isItemDragging(groupIndex: number, index: number): boolean {
  return dragging.value?.kind === "item" && dragging.value.groupIndex === groupIndex && dragging.value.index === index;
}

function isDropTarget(raw: string): boolean {
  return Boolean(dropTarget.value) && dropTarget.value === raw;
}
</script>

<template>
  <section class="favorites-view">
    <header class="head">
      <div>
        <h1>{{ t("favorites") }}</h1>
        <p class="subtle">{{ favorites.length }} {{ t("favorites") }}</p>
      </div>
      <div class="head-actions">
        <button type="button" class="primary" @click="emit('add')">{{ t("addFavorite") }}</button>
        <button type="button" class="ghost" @click="emit('refresh')">{{ t("refresh") }}</button>
      </div>
    </header>

    <input
      v-if="!loading && favorites.length"
      v-model="filter"
      type="search"
      class="search"
      :placeholder="t('searchFavorites')"
      :aria-label="t('searchFavorites')"
    />

    <p v-if="loading" class="empty">{{ t("loading") }}</p>
    <p v-else-if="!favorites.length" class="empty">{{ t("noFavorites") }}</p>

    <div v-else class="groups">
      <section
        v-for="(group, groupIndex) in groups"
        :key="group.view || '__all'"
        class="group"
      >
        <div
          class="group-head"
          :data-fav-drop="`group:${groupIndex}`"
          :class="{ dragging: isGroupDragging(groupIndex), 'drop-target': isDropTarget(`group:${groupIndex}`), collapsed: !isExpanded(group) }"
          :title="t('dragGroupHint')"
          role="button"
          :aria-expanded="isExpanded(group)"
          :aria-label="collapseLabel(group)"
          @click="toggleGroup(group)"
        >
          <span
            class="grip"
            aria-hidden="true"
            @pointerdown.prevent="onPointerDown($event, { kind: 'group', index: groupIndex })"
            @click.stop
          >⋮⋮</span>
          <span class="collapse-arrow" aria-hidden="true">{{ isExpanded(group) ? "▾" : "▸" }}</span>
          <svg class="group-icon" viewBox="0 0 16 16" aria-hidden="true">
            <path
              d="M2 4.2A1.2 1.2 0 0 1 3.2 3h3l1.4 1.6h5.2A1.2 1.2 0 0 1 14 5.8v6A1.2 1.2 0 0 1 12.8 13H3.2A1.2 1.2 0 0 1 2 11.8z"
              fill="none"
              stroke="currentColor"
              stroke-width="1.3"
              stroke-linejoin="round"
            />
          </svg>
          <span class="group-name">{{ groupLabel(group) }}</span>
          <span class="group-count">· {{ group.items.length }}</span>
        </div>

        <ul v-show="isExpanded(group)" class="list">
          <li
            v-for="(favorite, itemIndex) in group.items"
            :key="favorite.fullName"
            class="row"
            :data-fav-drop="`item:${groupIndex}:${itemIndex}`"
            :class="{ dragging: isItemDragging(groupIndex, itemIndex), 'drop-target': isDropTarget(`item:${groupIndex}:${itemIndex}`) }"
          >
            <span
              class="grip"
              aria-hidden="true"
              @pointerdown.prevent="onPointerDown($event, { kind: 'item', groupIndex, index: itemIndex })"
            >⋮⋮</span>
            <button type="button" class="open" @click="emit('open', favorite)">
              <span class="star" aria-hidden="true">★</span>
              <span class="name">{{ favorite.fullName }}</span>
            </button>
            <button
              v-if="!readOnly"
              type="button"
              class="build"
              :title="t('favoriteBuild')"
              :aria-label="t('favoriteBuild')"
              @click="emit('build', favorite)"
            >
              ▶
            </button>
            <button
              type="button"
              class="remove"
              :title="t('unfavorite')"
              :aria-label="t('unfavorite')"
              @click="emit('remove', favorite)"
            >
              ×
            </button>
          </li>
        </ul>
      </section>
    </div>
  </section>
</template>

<style scoped>
.favorites-view {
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
  gap: 8px;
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

.search {
  width: 100%;
  padding: 8px 11px;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--panel-soft);
  color: var(--text);
  font: inherit;
  outline: none;
}

.search:focus {
  border-color: var(--accent);
}

.primary,
.ghost {
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  padding: 6px 12px;
  font-size: 12px;
  cursor: pointer;
}

.primary {
  background: var(--accent);
  border-color: var(--accent);
  color: var(--panel);
  font-weight: 600;
}

.ghost {
  background: transparent;
  color: var(--text);
}

.ghost:hover {
  background: var(--panel-soft);
}

.empty {
  color: var(--muted);
  font-size: 13px;
  padding: 24px 4px;
  margin: 0;
}

.groups {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.group-head {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 4px;
  color: var(--text);
  font-size: 14px;
  font-weight: 700;
  letter-spacing: 0.02em;
  border-radius: var(--radius-sm);
  cursor: pointer;
}

.collapse-arrow {
  flex: none;
  color: var(--muted);
  font-size: 12px;
  width: 12px;
  text-align: center;
  user-select: none;
}

.group-head:hover .collapse-arrow {
  color: var(--accent);
}

.group-icon {
  width: 16px;
  height: 16px;
  flex: none;
  color: var(--accent);
}

.group-head:hover {
  background: var(--panel-soft);
}

.group-head.drop-target,
.row.drop-target {
  outline: 2px dashed var(--accent);
  outline-offset: -2px;
}

.group-head.dragging,
.row.dragging {
  opacity: 0.45;
}

.group-name {
  flex: 1;
}

.group-count {
  color: var(--muted);
  font-weight: 500;
  font-size: 12px;
  letter-spacing: 0;
}

/* ⋮⋮ 把手：加大热区（padding + 行高），让 pointerdown 更容易命中。 */
.grip {
  flex: none;
  color: var(--muted);
  font-size: 14px;
  line-height: 1;
  letter-spacing: -2px;
  user-select: none;
  touch-action: none;
  cursor: grab;
  padding: 8px 10px;
  border-radius: 6px;
  transition: background 0.12s, color 0.12s;
}

.grip:hover {
  background: var(--accent-soft);
  color: var(--accent);
}

.grip:active {
  cursor: grabbing;
}

.row .grip {
  align-self: center;
}

.list {
  list-style: none;
  margin: 4px 0 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.row {
  display: flex;
  align-items: stretch;
  gap: 6px;
}

.open {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 11px 12px;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--panel);
  color: var(--text);
  text-align: left;
  cursor: pointer;
}

.open:hover {
  background: var(--accent-soft);
  border-color: var(--accent);
}

.star {
  color: var(--accent);
  font-size: 14px;
  flex: none;
}

.name {
  font-weight: 600;
  font-size: 13px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.build,
.remove {
  width: 40px;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--muted);
  font-size: 15px;
  cursor: pointer;
}

.build:hover {
  background: var(--accent-soft);
  color: var(--accent);
  border-color: var(--accent);
}

.remove:hover {
  background: color-mix(in srgb, var(--danger) 12%, transparent);
  color: var(--danger);
  border-color: var(--danger);
}
</style>
