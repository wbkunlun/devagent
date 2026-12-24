# devagent 替代烛龙增量：CliAdapter / worktree / 触发

日期：2026-12-24 ｜ 上游：`docs/specs/2026-12-23-skeleton-design.md`（v1）、
`docs/specs/2026-12-24-free-mode-delta.md`、执行计划
`docs/superpowers/plans/2026-12-24-zhulong-parity.md`

## 已落地（P0）

- `executor.WorkspaceProvider`：适配器可声明工作目录；runner 的验收门
  （`RunTestCmdIn`）与差异检测（`ChangedSince`）都在该目录执行，默认 `ticket.Repo`。
- `executor.CliAdapter`：每次运行在 `<queue>/work/<slug>/repo` 创建 detached
  `git worktree`（从 repo 当前 HEAD），agent CLI 在 worktree 中工作；跑完把提交
  挂到分支 `devagent/<slug>` 再移除 worktree（主检出不被触碰）。
  - 命令模板 `adapter.command`；`{{PROMPT}}` 占位符或 stdin 传 prompt。
  - 子进程独立进程组（`Setpgid`），上下文超时整组 SIGKILL。
  - 末行 `TASK_OK` / `TASK_FAILED: <reason>` 决定 `Done`；`Done=false` 时
    `Diagnosis` 仍为空（诚实边界）。
  - `adapter.env_pass` 白名单透传父进程环境变量（如网关 `ANTHROPIC_*`）。
- `scripts/run-loop.sh`：外部常驻触发（bash 3.2）；`devagent.example.yaml` 示例配置。

## 边界（仍未做）

见计划末尾「后续」。审查仍默认 `StubReviewer`（`--review api` 在 P1 Task 6）。
- `push_on_green` 与 worktree 适配器互斥：Cleanup 已在差异提取后移除 worktree，
  push 阶段若对 workdir 执行 `git push` 会失败；push/PR 策略整体在「后续」。
- `adapter.kind=cli` 缺 `adapter.command` 在 config 加载期（`config.Validate`）即报错
  （`devagent run` rc=1），不是运行期 rc=2；`buildAdapter` 的同名校验仅作兜底。

## 手动试跑（受控，单张票）

1. `make check && make build`
2. `cp devagent.example.yaml devagent.yaml`（按需改 `adapter.command` / env）
3. 写一张封闭小单到 `.devagent/queue/pending/2026-12-24-<slug>.md`，`devagent lint <file>` 至 0 error
4. `./.build/devagent run --config devagent.yaml --now 2026-12-24T21:00:00+08:00`
5. 看 `reports/<slug>.md`、`done/`（或 `failed/`）、`audit/audit.jsonl`、`git -C <repo> log devagent/<slug>`
6. 人工复核后 `git -C <repo> merge devagent/<slug>`（或 cherry-pick）
