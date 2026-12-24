# devagent 骨架设计（v1）

日期：2026-12-23 ｜ 设计方式：主会话单线程（烛龙模式实证提炼 + poteto 方法论 + opsagent 复用模式）
关联需求：DPMS 571352（搭建离席开发Agent仓库骨架）
输入：烛龙实战脚本取证（~/.claude/evening、~/.claude/console/ops，只读）× 土豆姐方法论 × opsagent 骨架复用件

---

## 1. 定位与范围

- 单二进制 CLI（`devagent run|triage|lint|version`），配置驱动，不绑个人环境。
- 核心闭环（默认开）：**票据 → lint 门禁 → 队列 → runner（适配器执行 → 测试 → commit → 门禁全绿后 push）→ 归档 → 分诊 → 复盘回流**。
- 插件位（默认关）：DPMS / 企微 / VCS 通道 / 定时触发器——只留接口与桩。
- Out of scope（骨架期）：真模型接入（分诊模型桩固定响应）、真实 agent CLI 集成（适配器只跑脚本）、Web UI、多机分布式、插件具体实现。

## 2. 烛龙模式 → devagent 机制映射（保真度即验收）

| 烛龙实证模式（file:line） | devagent 机制 |
| --- | --- |
| 唯一锁防重入（evening-runner.sh:5,20,LOCK） | `queue.Lock`：flock 文件锁，二次进入直接退出 |
| 时段闸门+周末全天（:78-90 night_in_window） | `gate.Window` 配置驱动（start/end/workdaysOnly），窗口判定抽成纯函数 |
| 时钟注入缝（:51-56 NIGHT_FAKE_NOW/DOW，DPMS 561213） | `gate.Clock` 接口注入 everywhere（gate/queue 新鲜度/triage snooze）——回放确定性基石 |
| 触发归因（:32-35 教训：旁路无法归因） | runner 每轮首行审计事件 `run_start{argv,caller}` |
| 队列原子 mv+新鲜度跳过（IMP-0135） | `queue.Claim/Done/Fail` 唯一迁移入口：.tmp 写入+rename，60s 新鲜度跳过 |
| task-lint ERROR 清零才入队 | `ticket.Validate → []Issue{Severity,Rule,Line}`：必填字段/验收勾选/开放探索措辞/模板占位/反例（stash 冲突）规则全保留 |
| commit 与 push 分离（IMP-0124/0663/0668） | `runner` 协议：agent 产物 commit 归属记录；push 由 runner 门禁全绿后统一执行，结果落审计 |
| 全量门禁一夜一次（IMP-0290 收敛计数） | runner 内置 `verifyBudget` 计数器，超 1 次产生 WARN 审计事件 |
| 分诊确定性规则清单（auto_triage.py POLICY） | `triage.Rule` 表驱动注册，全部确定性；规则全 Skip 才进 `ModelJudge`（桩固定响应） |
| 必须人拍板白名单+snooze 强制（:46-56） | `Escalator.Escalate(finding, decision, snoozeHours)`——**没有 snooze 参数无法调用**（类型强制防刷屏） |
| 状态落盘 0600 原子写（load_state/save_state） | `state.Store`：JSON tmp+rename+0600；snooze{kind:ident}/lastEscalate/降级计数 |
| 降级计数（MODEL_FAIL_COOLDOWN_ROUNDS） | 分诊模型连续失败 N 轮内不再重试（状态记数），全走确定性规则 |
| 复盘 accept/reject 证据制 | `retro.Item{Status,Evidence}`：reject 必须带 `file:line` 级理由（校验器强制），accept 生成成批实施票据 |
| NO_PROXY 代理陷阱（runner :13-16 整夜全线失败教训） | 执行器 env 构建显式管理代理/NO_PROXY，文档化 + 审计事件记录生效值 |
| **独立审查分离（2026-12-24 opsagent PR#10/11 实战）** | `review.Reviewer` 独立审查阶段：**作者≠审查者**——runner 在执行后拉独立 reviewer（全新上下文，只读），verdict 控制归档去向（approve→done / request-changes→修复轮）；审查发现强制落 `retro` 台账，不许只留在会话里 |
| **错两次写成检查器（poteto 元规则）** | `retro.Item.Recurrences` 计数：同一 finding 类第 2 次出现 → 自动生成「门禁候选」改进项（人工裁决后实施为 gate/checker）——opsagent `check_deps.sh` 即此机制首例（独立审查发现→检查脚本） |

## 3. 目录与包

```
devagent/  (module github.com/wbkunlun/devagent)
├── cmd/devagent/          run（runner 一轮）/ triage（分诊一轮）/ lint <files> / version
├── internal/
│   ├── ticket/            票据模型+Parse+Validate（Issue 列表）——含糊票据进不了队列（类型层拒绝）
│   ├── queue/             生命周期：Load/Claim/Done/Fail/Park + Lock + FreshnessSkip（唯一迁移入口，原子 mv）
│   ├── gate/              时段闸门：Window 配置+Clock 注入+纯函数 Open()；触发归因事件
│   ├── runner/            消费协议：串行、优先级、两层超时（scale 分级）、commit/push 分离、验证收敛计数
│   ├── executor/          Adapter 接口：Prepare/Run/Cleanup；ScriptAdapter（跑配置脚本，骨架默认）；CliAdapter 留位
│   ├── triage/            Rule 表驱动引擎 + ModelJudge 接口（桩）+ Escalator（无 snooze 参数不可调）+ 降级计数
│   ├── state/             JSON 状态落盘（tmp+rename+0600）+ 审计 JSONL 独立哈希链（opsagent store 模式复用）
│   ├── review/            独立审查阶段：Reviewer 接口（全新上下文/只读）+ Finding 模型 + verdict→归档闸 + 发现强制落台账
│   ├── retro/             改进台账：Item 状态机（open/accepted/rejected）+ Recurrences 计数（错两次→门禁候选）+ reject 证据校验 + 批次票据生成
│   └── plugin/            插件接口位+stub（dpms/wecom/vcs/cron 默认全关，feature-gate 常量）
├── eval/                  回放评测一等公民：cases/ + fixtures/（合成票据+合成仓库+假执行脚本）
├── scripts/               check_secrets（域名+IP 同级）/ check_agents_md / check_clock
├── .github/workflows/ci.yml
├── Makefile / .golangci.yml / AGENTS.md（≤40 行 enforced-by）/ .gitignore
└── docs/specs/            本文档
```

## 4. 核心类型（签名即契约）

### internal/ticket
```go
type Ticket struct {
    Slug       string        // 文件名核心，报告产物命名锚点
    Title      string        // 动词开头 ≤30 字
    Repo       string        // 必须是 git 仓
    DPMS       string        // id | auto | none
    TestCmd    string        // 行为级验证命令（纯语法门不算）
    Scope      []string      // 相对 repo 的改动路径白名单
    Priority   int           // 数字小先跑
    Team       string        // off | full（默认 off）
    Scale      string        // S/M/L/XL → 建议超时
    TimeoutMin int           // 覆盖 scale 默认
    Created    time.Time
    Acceptance []string      // `- [ ]` 可机器判定勾选项 ≥1（强制）
    NotDo      []string      // ≥2 条（强制）
    Raw        []byte        // 原文（审计与重放）
}
func Parse(path string) (*Ticket, error)              // YAML + 结构校验
func (t *Ticket) Validate() []Issue                   // Severity{Error,Warn}；lint 命令 exit code 由 Error 数决定
type Issue struct{ Severity; Rule string; Line int; Msg string }
// 内置规则（表驱动）：必填字段/验收勾选/不做条数/开放探索措辞（自行判断|找重构点|全面巡检→须 team:off 或拆封闭单）/
// 模板占位残留/stash 反例冲突/repo 非 git 仓/dpms 非法值
```

### internal/queue
```go
type Queue struct{ Root string; Clock func() time.Time; Audit *state.Audit }
func Open(root string, clk func() time.Time, audit *state.Audit) (*Queue, error)
func (q *Queue) Load() ([]*ticket.Ticket, error)            // pending/ 按 priority,created 排序
func (q *Queue) FreshnessSkip(d time.Duration) bool         // 60s 内有新文件 → 跳过本轮（防读到写一半）
func (q *Queue) Claim(t *Ticket) error                      // pending → work/（原子 mv+审计事件）
func (q *Queue) Done(t *Ticket, r ExecResult) error         // work → done/ + 报告命名含 slug
func (q *Queue) Fail(t *Ticket, r ExecResult) error         // work → failed/ + 证据
func (q *Queue) Park(t *Ticket, reason string) error        // work → paused/（待确认清单不进消费）
func Lock(dir string) (release func(), err error)           // flock 唯一锁；二次进入 err=ErrLocked
```

### internal/gate
```go
type Clock interface{ Now() time.Time }                    // 真实实现 + FakeClock（HHMM/DOW 注入，烛龙 DPMS 561213 语义）
type Window struct{ StartHM, EndHM int; WeekendOpen bool } // 配置驱动，默认 1830/0900/true
func (w Window) Open(c Clock, force bool) bool             // 纯函数，可直接单测注入断言
type Trigger struct{ Argv []string; CallerChain string }   // 触发归因：runner 首事件强制记录
```

### internal/executor
```go
type ExecResult struct {
    Done       bool     // 诚实边界：false 时 Diagnosis 必空
    CommitSHA  string
    PushStatus string   // "skipped(agent-only)" | "ok" | "failed: reason"
    VerifyRuns int      // 全量门禁执行次数（收敛计数 >1 产生 WARN）
    Diagnosis  string
    Gaps       []string // 明说没查清什么
    Evidence   string   // 报告/日志产物路径
}
type Adapter interface {
    Prepare(ctx context.Context, t *ticket.Ticket, ws string) error   // 工作区准备
    Run(ctx context.Context, t *ticket.Ticket, ws string) (ExecResult, error)
    Cleanup(ctx context.Context, ws string) error
}
// ScriptAdapter：骨架默认——按票据配置跑一个脚本并断言退出码（合成评测用）
// CliAdapter：留位（驱动真实编码 agent CLI；子进程加固配方 stdin=CLOSED/CI=1/TERM=dumb 写进 doc.go）
```

### internal/triage
```go
type Finding struct{ Kind string; ID string; Detail string; At time.Time }  // imp|alert|failed_run|timeout|unknown
type Decision struct {
    Op        string   // reject|requeue|archive|ack|snooze|escalate
    Reason    string   // escalate 外必须带可复核理由
    SnoozeH   int
    ByRule    string   // 命中的规则 id（确定性可归因）
}
type Rule interface{ ID() string; Match(f Finding, s *state.Store) (Decision, bool) }  // bool=适用
// 内置规则（表驱动，全部确定性）：重复驳回/陈旧归档/超时重排+规模抬升/环境类重排/空跑归档/时间装不下升级
type ModelJudge interface{ Judge(ctx, []Finding) ([]Decision, error) }     // 桩：固定响应；真模型接入单另做
type Escalator interface {
    // snoozeHours 必填：不给 snooze 的 escalate 编译不过（防刷屏的类型强制）
    Escalate(f Finding, d Decision, snoozeHours int) error
}
type Engine struct{ /* rules, judge, escalator, store, cooldown */ }
func (e *Engine) RunRound(ctx context.Context, findings []Finding) ([]Decision, error)
// 顺序：确定性规则 →（全 Skip 的）ModelJudge → 降级计数（连续失败 N 轮跳过模型）→ escalate 必 snooze
```

### internal/review（独立审查阶段——自我提升的入口）
```go
// 铁律：作者≠审查者。Reviewer 必须以独立上下文运行（骨架默认 StubReviewer=
// 确定性核查器；真 agent reviewer 经子进程适配器跑，doc.go 声明独立进程语义）。
// Reviewer 只读：不修改工作区、不 commit、不 push——产出只有 Findings+Verdict。
type ReviewInput struct {
    Ticket   *ticket.Ticket
    Diff     string        // 本次产物 diff（runner 提取）
    Report   string        // ExecResult 报告与验证产物路径
    AuditRef string        // 审计链位置（reviewer 可复核）
}
type ReviewFinding struct {
    Severity  string // blocking|major|minor|nit
    Loc       string // file:line（强制形态，审查发现必须可定位）
    Issue     string
    Suggestion string
}
type Verdict string // approve | request_changes
type ReviewResult struct {
    Verdict  Verdict
    Findings []ReviewFinding
    Reviewer string // reviewer 标识（独立归因）
}
type Reviewer interface {
    Review(ctx context.Context, in ReviewInput) (ReviewResult, error)
}
// StubReviewer：确定性核查器（骨架默认）——审计链 Verify、报告含 slug、
// scope 白名单越界检测、验收命令产物存在性；全部机器可判定
// SubprocessReviewer：留位（无头 agent 子进程；独立进程=独立会话，不给作者上下文）
// runner 接线：verdict=request_changes → 计入失败轮 + Findings 逐条落 retro 台账；
// verdict=approve 且 Findings 非空 → Findings 落台账（approve 不等于零发现）
```

### internal/state + internal/retro + internal/plugin
```go
type Store struct{ /* path */ }   // Load/Save：tmp+rename+chmod0600；内容含 Snooze/LastEscalate/Cooldown
type Audit struct{ Dir string }   // JSONL 独立哈希链（复用 opsagent store 模式）+ Verify
type Item struct {
    ID, Title string
    Status    string   // open|accepted|rejected
    Evidence  string   // file:line 形态（reject 强制）
    Recurrences int    // 同类 finding 出现次数——错两次写成检查器的计数器
}
func (i *Item) Reject(reason string) error  // reason 必须含 file:line 形态，否则 error（证据制）
func Batch(items []Item) *ticket.Ticket     // accepted → 成批实施票据
// Record(finding) → 同类 Item 已存在则 Recurrences++；==2 时自动生成
// 「门禁候选」改进项（人工裁决后实施为 gate/checker——opsagent check_deps.sh 先例）
type Registry struct{}                       // 插件注册：feature-gate 常量全 false 默认；Enable(name) 显式开
```

## 5. Walking skeleton（合成端到端回放）

fixture：`eval/fixtures/simple-fix/`——合成 git 仓库 + 一张合规格票据（修一个文件里的 typo，验收=`grep -q` 机器判定）+ 一个 ScriptAdapter 脚本（sed 替换 + 跑验收命令 + git commit）。

`make replay` 全链路（注入时钟、TQ 根指向临时目录）：
1. `lint` 票据 → 0 Error；同时 lint 一张**坏票据**（无验收勾选）→ 恰好 1 Error（门禁证明自己会拦）
2. queue.Load → Claim → runner（ScriptAdapter）→ 验收命令绿 → commit → push=skipped
3. **独立审查闸**：StubReviewer 核查（审计链 Verify/slug/scope/产物）→ verdict=approve → Done 归档；另一合成场景 verdict=request_changes（scope 越界 finding）→ Findings 落 retro 台账 + 归档去向 changed/
4. triage 对合成 finding（timeout 类）走确定性规则 → Decision{requeue}；对 escalate 决策验证 snooze 强制（编译期+运行期双证）
5. 断言：归档位置正确、审计 JSONL 哈希链 Verify 过、报告名含 slug、两次回放字节级一致
6. **坏票据进不了队列**（queue.Load 自动 lint，Error>0 → Park 到 paused/ 并留审计）
7. **错两次→门禁候选**：同一 finding 类 Record 两次 → 台账自动出现「门禁候选」项（断言）

## 6. CI 门禁（七 job，与 opsagent 同构）

lint（gofmt/vet/clock：internal 禁直调 time.Now）/ test / replay / coverage（核心包 ≥85%）/ secrets（域名+IP 同级）/ agents-md（≤40 行 enforced-by）/ negative-tests（伪造 escalate 无 snooze 编译失败、绕过 queue 直接 mv 文件样例被审计断言、非法状态迁移不可达）

## 7. 实现风险红线

1. internal 全链路禁直调 time.Now（Clock 注入），check_clock 钉死
2. 状态迁移只存在于 queue 包四函数——绕过（直接 mv）= negative-test 必须编译/断言失败
3. Escalate 无 snooze 参数编译不过——负向编译样例①
4. ExecResult.Done=false 时 Diagnosis 必须为空——诚实边界不变量测试
5. 验证收敛计数 >1 必产生 WARN 审计事件——测试钉死
6. 审计 JSONL 篡改被 Verify 检出——测试钉死
7. 脚本 bash 3.2 兼容；变量一律 ${}（macOS UTF-8 全角吞名坑，opsagent 实录）
8. 密钥红线：内网域名与 IP 同级（check_secrets denylist 含 webank/stgwebank/weoa 域名形态）
9. plugins 默认全关：`go build` 后二进制不含任何插件实现（import 图断言）
10. Agent PR 贴回放报告与审计产物路径（人工审查只看验证产物）
11. **审查独立性**：Reviewer 实现不得接收作者上下文/不得持有写权限（接口签名层面：ReviewInput 不含工作区写句柄）——SubprocessReviewer 文档写明独立进程语义
12. **发现必须落台账**：ReviewResult.Findings 非空时 runner 若未调 retro.Record → 审计 WARN + 回放断言红（发现丢失=管道漏洞）
13. **approve≠零发现**：Findings 非空且 verdict=approve 的用例必须落台账（审查发现与归档去向解耦）
