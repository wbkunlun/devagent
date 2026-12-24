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
  - 末行必须是裸 `TASK_OK`（exit 0 但无确认也判失败）；`TASK_FAILED: <reason>`
    判失败；`Done=false` 时 `Diagnosis` 仍为空（诚实边界）。
  - `adapter.env_pass` 白名单透传父进程环境变量（如网关 `ANTHROPIC_*`），但不能
    覆盖已加固的变量（allowlist / `NO_PROXY` / `DEVAGENT_*`）。
  - worktree 崩溃恢复：Prepare 前先 `git worktree prune`，清掉「已登记但目录已
    丢失」的残留 worktree。
- `scripts/run-loop.sh`：外部常驻触发（bash 3.2）；`devagent.example.yaml` 示例配置。

## 已落地（P1）

- `internal/llm/http.go`：Anthropic-compatible Messages HTTP client
  （`llm.HTTPClient`），`BaseURL` 前缀 + `/v1/messages`，usage/cache 计量 1:1
  映射到 `llm.Usage`。
- `--review api`：`cmd/devagent/run.go` 的 `buildReviewer`（env 门控
  `DEVAGENT_LLM_BASE_URL` / `DEVAGENT_LLM_API_KEY`，model 用 `--llm-model` 或
  `DEVAGENT_LLM_MODEL`）；默认仍是 `StubReviewer`。
- `triage --apply`：执行 requeue/archive 动作（全程持 `queue.Lock`），escalate 落
  `<state_dir>/outbox/outbox.jsonl`（`internal/notify`，纯本地 append，不联网）；
  outbox 失败非致命并留 `notify_failed` 审计。
- `devagent retro`：`list|accept|reject|batch`；`batch` 把 accepted 项写成
  `pending/<date>-imp-batch.md`（yaml 转义 frontmatter、git repo 校验）。

## 边界（仍未做）

见计划末尾「后续」。审查默认仍是 `StubReviewer`；`--review api` 已接（P1），见「已落地（P1）」。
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
