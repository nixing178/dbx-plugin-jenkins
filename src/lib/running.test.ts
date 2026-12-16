import { describe, expect, it } from "vitest";
import { runningJobs } from "./running";
import type { ExecutorInfo } from "../types";

function row(overrides: Partial<ExecutorInfo> = {}): ExecutorInfo {
  return {
    node: "built-in",
    nodeOffline: false,
    index: 1,
    idle: false,
    jobName: "demo",
    buildNumber: 12,
    building: true,
    timestamp: 1_700_000_000_000,
    estimatedDuration: 60_000,
    duration: 30_000,
    result: "",
    pending: false,
    ...overrides,
  };
}

describe("runningJobs", () => {
  it("只保留被占用的槽位，空闲槽位不进入列表", () => {
    const rows = [
      row({ index: 1, jobName: "alpha", buildNumber: 1 }),
      row({ index: 2, idle: true, jobName: "", buildNumber: 0, building: false }),
      row({ index: 3, jobName: "beta", buildNumber: 2 }),
    ];
    expect(runningJobs(rows).map((item) => item.jobName)).toEqual(["alpha", "beta"]);
  });

  it("待启动（pending）与收尾中（settling）也算正在执行", () => {
    const rows = [
      row({ index: 1, pending: true, buildNumber: 0, jobName: "" }),
      row({ index: 2, building: false, jobName: "wrapping", buildNumber: 5 }),
      row({ index: 3, idle: true, jobName: "", buildNumber: 0 }),
    ];
    expect(runningJobs(rows)).toHaveLength(2);
    expect(runningJobs(rows)[1].jobName).toBe("wrapping");
  });

  it("保持后端顺序（节点顺序 + 槽位序号），不去重", () => {
    const rows = [
      row({ node: "agent-a", index: 2, jobName: "same" }),
      row({ node: "built-in", index: 1, jobName: "same" }),
      row({ node: "agent-b", index: 1, jobName: "other" }),
    ];
    const result = runningJobs(rows);
    expect(result.map((item) => `${item.node}#${item.index}`)).toEqual([
      "agent-a#2",
      "built-in#1",
      "agent-b#1",
    ]);
  });

  it("空列表返回空数组", () => {
    expect(runningJobs([])).toEqual([]);
  });

  it("全部空闲时返回空数组", () => {
    const rows = [
      row({ idle: true, jobName: "", buildNumber: 0, building: false }),
      row({ index: 2, idle: true, jobName: "", buildNumber: 0, building: false }),
    ];
    expect(runningJobs(rows)).toEqual([]);
  });
});
