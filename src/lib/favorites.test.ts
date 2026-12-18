import { describe, expect, it } from "vitest";
import type { Favorite, JobDetail, JobSummary } from "../types";
import {
  favoriteNames,
  filterFavoriteGroups,
  filterFavoriteJobs,
  flattenGroups,
  groupFavorites,
  isFavorite,
  moveFavoriteWithinGroup,
  moveGroup,
  parseDropTarget,
  resolveDrop,
  resolveFavoriteBuildAction,
  toggleFavorite,
} from "./favorites";

function fav(fullName: string, addedAt = 1, view = ""): Favorite {
  return { fullName, folder: "", view, addedAt };
}

function job(fullName: string): JobSummary {
  return {
    name: fullName.split("/").pop() ?? fullName,
    fullName,
    url: "",
    color: "blue",
    isFolder: false,
    status: "success",
    building: false,
  };
}

describe("favoriteNames", () => {
  it("fullName 集合去重，便于 O(1) 判断", () => {
    const names = favoriteNames([fav("a"), fav("b"), fav("a")]);
    expect(names.size).toBe(2);
    expect(names.has("a")).toBe(true);
    expect(names.has("b")).toBe(true);
  });

  it("空列表返回空 Set", () => {
    expect(favoriteNames([]).size).toBe(0);
  });
});

describe("isFavorite", () => {
  it("区分已收藏与未收藏", () => {
    const items = [fav("team/demo")];
    expect(isFavorite(items, "team/demo")).toBe(true);
    expect(isFavorite(items, "other")).toBe(false);
  });
});

describe("toggleFavorite", () => {
  it("未收藏则追加，保留 folder/view 上下文并写入 addedAt", () => {
    const result = toggleFavorite([], {
      fullName: "team/demo",
      folder: "team",
      view: "Builds",
      addedAt: 0,
    });
    expect(result).toHaveLength(1);
    expect(result[0]).toMatchObject({
      fullName: "team/demo",
      folder: "team",
      view: "Builds",
    });
    expect(result[0].addedAt).toBeGreaterThan(0);
  });

  it("已收藏则移除", () => {
    const result = toggleFavorite([fav("team/demo")], {
      fullName: "team/demo",
      folder: "",
      view: "",
      addedAt: 0,
    });
    expect(result).toHaveLength(0);
  });

  it("切换返回新数组，不修改入参", () => {
    const original = [fav("a")];
    toggleFavorite(original, { fullName: "b", folder: "", view: "", addedAt: 0 });
    expect(original).toHaveLength(1);
  });

  it("新项插到同 view 块尾，保持同组连续（与后端 Add 一致）", () => {
    const items = [fav("a", 1, "Builds"), fav("b", 2, "Ops")];
    const result = toggleFavorite(items, { fullName: "c", folder: "", view: "Builds", addedAt: 0 });
    expect(result.map((i) => i.fullName)).toEqual(["a", "c", "b"]);
  });
});

describe("filterFavoriteJobs", () => {
  it("只保留 fullName 在收藏集合里的任务，保持原顺序", () => {
    const jobs = [job("a"), job("b"), job("c")];
    const result = filterFavoriteJobs(jobs, new Set(["a", "c"]));
    expect(result.map((item) => item.fullName)).toEqual(["a", "c"]);
  });

  it("空集合返回空数组", () => {
    expect(filterFavoriteJobs([job("a")], new Set())).toEqual([]);
  });
});

describe("groupFavorites", () => {
  it("按 view 聚合成组，保持首次出现的组顺序与组内顺序", () => {
    const groups = groupFavorites([fav("a", 1, "Builds"), fav("b", 2, "Ops"), fav("c", 3, "Builds")]);
    expect(groups.map((g) => g.view)).toEqual(["Builds", "Ops"]);
    expect(groups[0].items.map((i) => i.fullName)).toEqual(["a", "c"]);
    expect(groups[1].items.map((i) => i.fullName)).toEqual(["b"]);
  });

  it("view 为空的项归到空串组", () => {
    const groups = groupFavorites([fav("root", 1, ""), fav("x", 2, "Ops")]);
    expect(groups[0].view).toBe("");
    expect(groups[0].items[0].fullName).toBe("root");
  });

  it("空列表返回空数组", () => {
    expect(groupFavorites([])).toEqual([]);
  });
});

describe("moveFavoriteWithinGroup", () => {
  it("组内把某项移动到目标位置，其它组不变", () => {
    const groups = groupFavorites([
      fav("a", 1, "G1"), fav("b", 2, "G1"), fav("c", 3, "G1"), fav("x", 4, "G2"),
    ]);
    const moved = moveFavoriteWithinGroup(groups, 0, 0, 2);
    expect(moved[0].items.map((i) => i.fullName)).toEqual(["b", "c", "a"]);
    expect(moved[1].items.map((i) => i.fullName)).toEqual(["x"]);
  });

  it("返回新数组，不修改入参", () => {
    const groups = groupFavorites([fav("a", 1, "G1"), fav("b", 2, "G1")]);
    moveFavoriteWithinGroup(groups, 0, 0, 1);
    expect(groups[0].items.map((i) => i.fullName)).toEqual(["a", "b"]);
  });

  it("越界索引原样返回", () => {
    const groups = groupFavorites([fav("a", 1, "G1")]);
    expect(moveFavoriteWithinGroup(groups, 0, 5, 0)).toBe(groups);
  });
});

describe("moveGroup", () => {
  it("把整组移动到目标位置，组内顺序不变", () => {
    const groups = groupFavorites([
      fav("a", 1, "G1"), fav("b", 2, "G2"), fav("c", 3, "G3"),
    ]);
    const moved = moveGroup(groups, 0, 2);
    expect(moved.map((g) => g.view)).toEqual(["G2", "G3", "G1"]);
    expect(moved[2].items.map((i) => i.fullName)).toEqual(["a"]);
  });

  it("越界索引原样返回", () => {
    const groups = groupFavorites([fav("a", 1, "G1")]);
    expect(moveGroup(groups, -1, 0)).toBe(groups);
  });
});

describe("flattenGroups", () => {
  it("按组顺序展开为 fullName 数组，供 reorder RPC 使用", () => {
    const groups = groupFavorites([
      fav("a", 1, "G1"), fav("b", 2, "G2"), fav("c", 3, "G1"),
    ]);
    expect(flattenGroups(groups)).toEqual(["a", "c", "b"]);
  });

  it("空分组返回空数组", () => {
    expect(flattenGroups([])).toEqual([]);
  });
});

describe("parseDropTarget", () => {
  it("解析组头与任务行的 data 属性", () => {
    expect(parseDropTarget("group:2")).toEqual({ kind: "group", index: 2 });
    expect(parseDropTarget("item:1:3")).toEqual({ kind: "item", groupIndex: 1, index: 3 });
  });

  it("非法或空字符串返回 null", () => {
    expect(parseDropTarget("")).toBeNull();
    expect(parseDropTarget(null)).toBeNull();
    expect(parseDropTarget("group:x")).toBeNull();
    expect(parseDropTarget("item:1")).toBeNull();
    expect(parseDropTarget("bogus:1:2")).toBeNull();
  });
});

describe("resolveDrop", () => {
  const groupDrag = { kind: "group" as const, index: 0 };
  const itemDrag = { kind: "item" as const, groupIndex: 1, index: 0 };

  it("组拖拽：拖到另一个组头有效，返回 from/to", () => {
    expect(resolveDrop(groupDrag, { kind: "group", index: 2 })).toEqual({
      kind: "group", from: 0, to: 2,
    });
  });

  it("组拖拽：拖到自身或任务行无效", () => {
    expect(resolveDrop(groupDrag, { kind: "group", index: 0 })).toBeNull();
    expect(resolveDrop(groupDrag, { kind: "item", groupIndex: 1, index: 0 })).toBeNull();
  });

  it("组内任务拖拽：拖到同组另一行有效", () => {
    expect(resolveDrop(itemDrag, { kind: "item", groupIndex: 1, index: 2 })).toEqual({
      kind: "item", groupIndex: 1, from: 0, to: 2,
    });
  });

  it("组内任务拖拽：跨组拖任务无效（需求限定组内）", () => {
    expect(resolveDrop(itemDrag, { kind: "item", groupIndex: 0, index: 1 })).toBeNull();
  });

  it("组内任务拖拽：拖到自身无效", () => {
    expect(resolveDrop(itemDrag, { kind: "item", groupIndex: 1, index: 0 })).toBeNull();
  });

  it("拖到组头上的任务拖拽无效", () => {
    expect(resolveDrop(itemDrag, { kind: "group", index: 1 })).toBeNull();
  });
});

describe("resolveFavoriteBuildAction", () => {
  function detail(overrides: Partial<JobDetail> = {}): JobDetail {
    return {
      name: "demo",
      fullName: "team/demo",
      url: "",
      color: "blue",
      description: "",
      inQueue: false,
      buildable: true,
      parameters: [],
      lastBuild: null,
      status: "success",
      ...overrides,
    };
  }

  it("不可构建的任务返回 disabled", () => {
    expect(resolveFavoriteBuildAction(detail({ buildable: false }))).toBe("disabled");
  });

  it("有参数的任务返回 params（就地弹参数框）", () => {
    expect(
      resolveFavoriteBuildAction(
        detail({ parameters: [{ name: "BRANCH", type: "StringParameterDefinition" } as never] }),
      ),
    ).toBe("params");
  });

  it("无参任务返回 direct（直接触发）", () => {
    expect(resolveFavoriteBuildAction(detail())).toBe("direct");
  });
});

describe("filterFavoriteGroups", () => {
  const groups = groupFavorites([
    fav("team/alpha", 1, "Builds"),
    fav("team/beta", 2, "Builds"),
    fav("ops/gamma", 3, "Ops"),
    fav("job2", 4, ""),
  ]);

  it("空查询返回原分组", () => {
    expect(filterFavoriteGroups(groups, "")).toBe(groups);
    expect(filterFavoriteGroups(groups, "   ")).toBe(groups);
  });

  it("按任务 fullName 模糊匹配，大小写不敏感，丢弃空组", () => {
    const result = filterFavoriteGroups(groups, "ALPHA");
    expect(result).toHaveLength(1);
    expect(result[0].view).toBe("Builds");
    expect(result[0].items.map((i) => i.fullName)).toEqual(["team/alpha"]);
  });

  it("保留原组顺序与组内顺序", () => {
    const result = filterFavoriteGroups(groups, "a");
    // alpha、beta（Builds）、gamma（Ops）都含 a；job2 不含。
    expect(result.map((g) => g.view)).toEqual(["Builds", "Ops"]);
    expect(result[0].items.map((i) => i.fullName)).toEqual(["team/alpha", "team/beta"]);
    expect(result[1].items.map((i) => i.fullName)).toEqual(["ops/gamma"]);
  });

  it("按视图名搜不到（需求只搜任务名）", () => {
    expect(filterFavoriteGroups(groups, "Builds")).toEqual([]);
  });

  it("无匹配返回空数组", () => {
    expect(filterFavoriteGroups(groups, "zzz")).toEqual([]);
  });
});
