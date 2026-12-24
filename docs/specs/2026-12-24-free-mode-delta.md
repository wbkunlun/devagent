# devagent 实现增量：自由调度（不再局限夜间模式）+ Go 骨架落地

日期：2026-12-24 ｜ 关联需求：无（本仓不走 DPMS）｜ 上游设计：`docs/specs/2026-12-23-skeleton-design.md`（v1）

## 1. 变更动机

- 2026-12-24 本机「烛龙夜间模式体系」已整体拆除（as-built 档案见
  `docs/archive/2026-12-24-zhulong-local-asbuilt/`）。
- 用户要求：在当前仓用 Go 实现该框架，且**不再局限夜间模式，而是自由决定**。

因此 v1 的「时段闸门（night window）」从**硬约束**改为**可插拔策略**：
默认 `FreePolicy`（任何时刻都可执行，由调用方 / 运行时自由决定），
原 `Window` 语义保留为可选的 `WindowPolicy`（配置驱动，向后兼容）。

## 2. 调度模型（gate）

```go
type Policy interface {
    ID() string
    Decide(c Clock, s Snapshot, force bool) Decision // Decision{Allow, Reason, Policy}
}
```

| 策略 | ID | 语义 |
|---|---|---|
| `FreePolicy`（默认） | `free` | 不设任何时间限制；何时跑由触发方/调用方决定（manual / loop / cron 插件 / 未来自治） |
| `WindowPolicy`（可选） | `window` | 兼容 v1：`Window{StartHM, EndHM, WeekendOpen}`，`Window.Open(clock, force)` 纯函数、跨零点窗口、周末全天、`--force` 绕过 |

配置（`devagent.yaml`，`schedule.mode` 默认 `free`）：

```yaml
schedule:
  mode: free        # free（默认）| window
  window:           # 仅 mode: window 时生效
    start_hm: 1830
    end_hm: 900
    weekend_open: true
```

`gate.Clock` 注入保持不变：`internal/` 禁直调 time.Now/Since/Until（`scripts/check_clock.sh` 钉死），
CLI 用 `--now`（RFC3339）注入 FakeClock 供回放确定性。

## 3. 实现清单（对照 v1 §3–§4）

| 包 | 实现要点 |
|---|---|
| `internal/ticket` | 票据 frontmatter+正文解析；表驱动校验（required/dpms/repo/scope/acceptance/notdo/placeholder/open_scope/stash/testcmd.echo_rc 等）；`Issue{Severity,Rule,Line,Msg}` |
| `internal/queue` | `Load`（自动 lint，ERROR/坏文件 → `paused/` + `.reason` + 审计）、`Claim/Done/Fail/Changed/Park` 唯一迁移入口、`FreshnessSkip`、`Lock`（flock，`ErrLocked`）、`reports/`、`changed/` 目录 |
| `internal/gate` | `Clock`/`FakeClock`、`Window.Open`、`FreePolicy`/`WindowPolicy`、`Trigger{Argv,CallerChain}` |
| `internal/runner` | `RunOnce`：锁 → Policy → 新鲜度 → Load → 逐单：Claim → 适配器 → 验收门 → 报告 → 独立审查 → 归档（done/changed/failed）→ 审计；`VerifyBudget` 超限 WARN；`PushOnGreen` 门禁全绿后推送；`ScaleTimeoutMin`（S45/M90/L180/XL360）+ `timeout_min` 覆盖 |
| `internal/executor` | `ExecResult`（诚实边界：`Done=false ⇒ Diagnosis 空`，`ValidateResult`）、`Adapter`、`ScriptAdapter`（显式 env：丢弃代理变量 + 注入 `NO_PROXY` + `DEVAGENT_*`）、`CliAdapter` 占位、`GitHead/ChangedSince/RunTestCmd` |
| `internal/review` | `Reviewer` 独立审查（作者≠审查者、只读）；`StubReviewer` 确定性核查：审计链 Verify、报告含 slug 且存在、scope 白名单越界；`Verdict` 控制归档去向；`SubprocessReviewer` 占位 |
| `internal/retro` | `Item` 状态机（open/accepted/rejected）、`Record` 指纹累计、第 2 次出现自动生成 `gate-candidate`（错两次写成检查器）、`Reject` 强制 file:line 证据、`Batch` 生成批次票据 |
| `internal/triage` | `Rule` 表驱动（6 条：duplicate_reject/timeout_requeue/env_requeue/empty_run_archive/overload_escalate/stale_archive）、`ModelJudge` 桩、降级计数与冷却、`Escalator.Escalate(f,d,snoozeHours)` 三参强制 snooze、`AuditEscalator` |
| `internal/state` | `Store`（JSON tmp+rename+0600、snooze/seen/model fail streak/cooldown）、`Audit` JSONL SHA-256 哈希链 + `Verify` |
| `internal/plugin` | `Registry` 全默认关；`Notifier/StoryTracker/VCSClient/Scheduler` 接口 + `Stub*`（`ErrDisabled`） |
| `internal/config` | YAML 配置 + 默认值（新增包；v1 §3 未列） |
| `cmd/devagent` | 子命令 `run` / `triage` / `lint` / `version`；`--now`、`--config`、`--schedule`、`--force` 等 |
| `eval/` | 合成回放：`TestReplay`（lint 好/坏票据、run 双轮、scope 越界→changed、坏票据→paused、重复 finding→gate-candidate、triage 两轮、审计链 Verify、**两次回放字节级一致**） |
| 工程门禁 | `Makefile (check: lint/test/coverage≥85%/replay/check-secrets/check-agents-md/negative-tests)`、`scripts/*.sh`、`.github/workflows/ci.yml`（7 job）、`AGENTS.md`（≤40 行，enforced-by）、`.golangci.yml` |

## 4. 相对 v1 的差异 / 决策记录

1. **自由调度**：`gate.Policy` + 默认 `FreePolicy`；`WindowPolicy` 可选（对应 v1 `Window`）。
2. 新增 `internal/config`（YAML 配置驱动）。
3. `queue` 增加 `changed/`（review request_changes 归档去向）与 `reports/`；`ExecResult` 复用自 `internal/executor`。
4. `triage.Decision` 增加 `finding_id` 字段（便于归因；其余字段与 v1 一致）。
5. `retro.GateCandidates()` 只返回 `kind == gate-candidate` 的条目；源条目只置 `GateCandidate=true` 标记。
6. 回放用 Go 测试实现（`eval/replay_test.go`，`make replay`），两次运行在**同一工作目录**下对比全部产物字节一致（时钟、git 日期全部固定）。
7. `ScriptAdapter` 的验收门由 runner 统一执行（`executor.RunTestCmd`）：`ExecResult.VerifyRuns`（adapter 报告）+ 1（runner 门）> `verify_budget`（默认 1）→ 审计 `verify_budget_warn`。
8. 适配器环境显式化：仅保留 `PATH/HOME/TMPDIR/LANG/LC_ALL/USER/SHELL`，丢弃 `http_proxy` 等，注入 `NO_PROXY`（默认 `127.0.0.1,localhost,::1`）。

## 4.1 独立审查后的加固（2026-12-24，第二轮）

- `state.Audit.Append` 拿审计文件自身的 `flock` 并在锁内重读链尾（并发 run + triage 不会写坏哈希链）。
- `queue.RecoverWork`：每轮拿到锁后先把 `work/` 里残留的票据 `.md` 收回 `pending/`（崩溃/归档失败不再静默丢单），写 `work_recovered` 审计。
- `triage`：`imp` finding 拿到任何决策即 `MarkSeen`（修复 `duplicate_reject` 规则不可达的死锁）。
- `runner.push` 与 `RunScript`/验收门共用 `executor.SafeEnv`（丢弃代理变量 + 注入 `NO_PROXY`）；`run_start` 之前记录 `exec_env` 审计事件（含生效 `no_proxy` 值）。`run_start` 在拿锁之前发出（锁占用轮也能归因）。
- `executor.ChangedSince` 的 `git diff/status` 都加 `-c core.quotePath=false`（中文路径不再被转义成八进制，避免 scope 误判）。
- `ticket` 解析：markdown 代码围栏（```/~~~）内不当标题/勾选项解析；标题只认 `^#{1,6}\s`；`testcmd.echo_rc` 不再锚定行尾。
- `gate.Window`：`StartHM==EndHM`（非零）视为关闭；`config.Validate` 在 `mode: window` 时拒绝相等窗口。
- `retro.normalize`：指纹化前把具体文件 token 归一为 `<file>`（同类缺陷换文件也能累计 Recurrences）。
- `runner`：Ledger 缺失而 review 有 findings 时写 `findings_dropped` 审计（红线12 的 WARN 路径）。
- `negative_tests.sh` 增加 import-图断言（构建二进制不得链接 `internal/plugin`）。
- `check_secrets.sh` 的 `docs/` 豁免明确为决策（v1 spec 正文自带内网域名词形用于规则说明；代码/脚本/配置全量扫描）；`Makefile` 增可选 `lint-extra`（golangci-lint 已装才跑）。

## 5. 明确不做（同 v1）

真模型接入（`StubJudge` 固定响应）、真实 agent CLI（`CliAdapter` 占位）、Web UI、多机分布式、
插件本体（DPMS/企微/VCS/cron 全部为 stub 且默认关）。

## 6. 验证

```bash
make check   # fmt/vet/clock + 单测 + coverage(≥85%) + replay + secrets + agents-md + negative-tests
```
