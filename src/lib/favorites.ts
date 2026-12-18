import type { Favorite, JobDetail, JobSummary } from "../types";

/** 收藏分组：view 为视图名，空串表示「全部任务」（收藏时不在具名视图内）。 */
export interface FavoriteGroup {
  view: string;
  items: Favorite[];
}

/** 收藏项的 fullName 集合，供列表行 O(1) 判断是否已收藏。 */
export function favoriteNames(items: Favorite[]): Set<string> {
  return new Set(items.map((item) => item.fullName));
}

export function isFavorite(items: Favorite[], fullName: string): boolean {
  return items.some((item) => item.fullName === fullName);
}

/**
 * 本地乐观切换：未收藏则追加（带当前上下文与时间戳），已收藏则移除。
 * 返回新数组，不修改入参；最终以后端 RPC 结果为准。
 */
export function toggleFavorite(items: Favorite[], target: Favorite): Favorite[] {
  if (items.some((item) => item.fullName === target.fullName)) {
    return items.filter((item) => item.fullName !== target.fullName);
  }
  const favorite: Favorite = {
    fullName: target.fullName,
    folder: target.folder,
    view: target.view,
    addedAt: target.addedAt > 0 ? target.addedAt : Date.now(),
  };
  // 与后端 Add 一致：插到同 view 块尾，保证同组连续。
  let insertAt = items.length;
  for (let i = 0; i < items.length; i++) {
    if (items[i].view === target.view) insertAt = i + 1;
  }
  const next = [...items];
  next.splice(insertAt, 0, favorite);
  return next;
}

/** 按 view 聚合成组，保持首次出现的组顺序与组内原顺序。 */
export function groupFavorites(items: Favorite[]): FavoriteGroup[] {
  const groups: FavoriteGroup[] = [];
  const indexByView = new Map<string, number>();
  for (const item of items) {
    let index = indexByView.get(item.view);
    if (index === undefined) {
      index = groups.length;
      indexByView.set(item.view, index);
      groups.push({ view: item.view, items: [] });
    }
    groups[index].items.push(item);
  }
  return groups;
}

/** 组内拖拽：把 from 位置的项移动到 to 位置；越界时原样返回。 */
export function moveFavoriteWithinGroup(
  groups: FavoriteGroup[],
  groupIndex: number,
  from: number,
  to: number,
): FavoriteGroup[] {
  const group = groups[groupIndex];
  if (!group || from < 0 || to < 0 || from >= group.items.length || to >= group.items.length) {
    return groups;
  }
  const next = groups.map((g) => ({ ...g, items: [...g.items] }));
  const [moved] = next[groupIndex].items.splice(from, 1);
  next[groupIndex].items.splice(to, 0, moved);
  return next;
}

/** 组拖拽：把 from 组移动到 to 位置，组内顺序不变；越界时原样返回。 */
export function moveGroup(
  groups: FavoriteGroup[],
  from: number,
  to: number,
): FavoriteGroup[] {
  if (from < 0 || to < 0 || from >= groups.length || to >= groups.length) return groups;
  const next = [...groups];
  const [moved] = next.splice(from, 1);
  next.splice(to, 0, moved);
  return next;
}

/** 展平为 fullName 数组（按组顺序 + 组内顺序），供 reorder RPC 落盘。 */
export function flattenGroups(groups: FavoriteGroup[]): string[] {
  return groups.flatMap((group) => group.items.map((item) => item.fullName));
}

/** 拖拽源：组头拖整个视图组，任务行拖组内某一项。 */
export type DragSource =
  | { kind: "group"; index: number }
  | { kind: "item"; groupIndex: number; index: number };

/** 拖拽落点（由元素上的 data-fav-drop 属性解析而来）。 */
export type DropTarget = DragSource;

/** 解析成功的移动意图，供组件 emit。 */
export type ResolvedDrop =
  | { kind: "group"; from: number; to: number }
  | { kind: "item"; groupIndex: number; from: number; to: number };

/** 解析 data-fav-drop="group:<idx>" 或 "item:<groupIdx>:<idx>"，非法返回 null。 */
export function parseDropTarget(raw: string | null | undefined): DropTarget | null {
  if (!raw) return null;
  const parts = raw.split(":");
  if (parts[0] === "group" && parts.length === 2 && /^\d+$/.test(parts[1])) {
    return { kind: "group", index: Number(parts[1]) };
  }
  if (
    parts[0] === "item" &&
    parts.length === 3 &&
    /^\d+$/.test(parts[1]) &&
    /^\d+$/.test(parts[2])
  ) {
    return { kind: "item", groupIndex: Number(parts[1]), index: Number(parts[2]) };
  }
  return null;
}

/**
 * 校验拖拽源与落点，产出移动意图；无效组合返回 null：
 * 组只能落到别的组头；任务只能落到同组另一行（跨组移动走「改归属」，本需求不做）。
 */
export function resolveDrop(source: DragSource, target: DropTarget): ResolvedDrop | null {
  if (source.kind === "group") {
    if (target.kind !== "group" || target.index === source.index) return null;
    return { kind: "group", from: source.index, to: target.index };
  }
  if (
    target.kind !== "item" ||
    target.groupIndex !== source.groupIndex ||
    target.index === source.index
  ) {
    return null;
  }
  return { kind: "item", groupIndex: source.groupIndex, from: source.index, to: target.index };
}

/** 收藏页点「构建」后的分流：不可构建 / 就地弹参数框 / 直接触发。 */
export type FavoriteBuildAction = "disabled" | "params" | "direct";

export function resolveFavoriteBuildAction(job: JobDetail): FavoriteBuildAction {
  if (!job.buildable) return "disabled";
  if (job.parameters?.length) return "params";
  return "direct";
}

/**
 * 按任务 fullName 模糊搜索分组（大小写不敏感），丢弃无匹配的空组，
 * 保留原组顺序与组内顺序。空查询原样返回入参（供调用方跳过过滤）。
 */
export function filterFavoriteGroups(groups: FavoriteGroup[], query: string): FavoriteGroup[] {
  const needle = query.trim().toLowerCase();
  if (!needle) return groups;
  const result: FavoriteGroup[] = [];
  for (const group of groups) {
    const items = group.items.filter((item) => item.fullName.toLowerCase().includes(needle));
    if (items.length) result.push({ view: group.view, items });
  }
  return result;
}

/** 只看收藏：按集合过滤任务，保持原始顺序。 */
export function filterFavoriteJobs(jobs: JobSummary[], names: Set<string>): JobSummary[] {
  return jobs.filter((job) => names.has(job.fullName));
}
