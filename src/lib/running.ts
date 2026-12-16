import type { ExecutorInfo } from "../types";

/**
 * 正在执行页的数据源：复用执行器槽位，过滤出被占用的行。
 *
 * 「占用」以 `!idle` 为准，与执行器面板口径一致：除了真正在跑的构建，
 * 还包括等待启动（pending）和构建刚结束还没释放槽位（settling）的瞬间。
 * 保持后端返回的节点顺序 + 槽位序号，不做去重 —— 并行构建确实会占多行。
 */
export function runningJobs(rows: ExecutorInfo[]): ExecutorInfo[] {
  return rows.filter((row) => !row.idle);
}
