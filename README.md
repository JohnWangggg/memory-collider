# Memory Collider

[![CI](https://github.com/JohnWangggg/memory-collider/actions/workflows/ci.yml/badge.svg)](https://github.com/JohnWangggg/memory-collider/actions/workflows/ci.yml)
[![release](https://img.shields.io/github/v/release/JohnWangggg/memory-collider)](https://github.com/JohnWangggg/memory-collider/releases)
[![license](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

[English](README.en.md) · [设计愿景](docs/NORTH_STAR.md) · [路线图](docs/ROADMAP.md) · [参考手册](docs/reference.zh.md) · [变更日志](CHANGELOG.md)

> **不做第二套记忆系统。从你授权的真实工作材料里，找出下一次同类任务最值得改的一步，先「只试这次」，用实际少返工的结果决定要不要留下。**

---

## 为什么做 Memory Collider？

个人 AI 记忆与宿主原生规则（如 Nowledge Mem 的后台规则/技能草稿、Claude Code auto-memory、Cursor Rules、Codex `AGENTS.md`）已经越来越擅长记录历史与整理偏好。但真正卡住日常提效的，往往不是“AI 记不住”，而是三件事：

1. **回音室陷阱（Local Optimum Trap）**
   只从自己历史里总结偏好，系统只会不断强化你「没报错但低效」的旧习惯。没有外部独立标准对照，很少有人会主动发现下一次同类任务里最该改的那一步。
2. **规则与记忆管理太重，普通人用不下去**
   强制先装一套记忆库、自己维护几十个 skill 文件、定期跑 CLI 清理，大多数人用几天就会弃坑。真正用得起来的形态应该是**零门槛（不装 Mem 也能用）**、每次只给**一条有证据的可验证动作**，先试一次、有效再留。
3. **跨宿主迁移与安全回滚缺位**
   当一条做法真正在实战里帮你减少了返工，想在 Claude Code、Cursor、Codex、OpenCode、OMP 等多端同步沿用、同时守住隐私脱敏边界和一键回滚，需要一套可审查的本地工程闭环。

Memory Collider 的核心闭环很克制：**零 Mem 冷启动的证据门禁复盘（`collider retro`）→ 一次只试一步 → 证实少返工后再事务编译到目标端并支持一键回滚**。Nowledge Mem 知识图谱作为**可选进阶增强源**保留，不再作为首跑前提（`v0.7` 演进路线见 [路线图](docs/ROADMAP.md) 与 [设计愿景](docs/NORTH_STAR.md)）。

---

## 工作原理

```mermaid
flowchart LR
    subgraph Local["你的真实上下文（本地）"]
        G["Nowledge Mem 图谱\nCommunities · Crystals · Bridges"]
        S["6 源会话轨迹\n含零报错的顺畅日常会话"]
    end

    subgraph External["外部高标参考池（role: benchmark）"]
        B["方法论包 / 同伴 Subgraph OKF\n只读对照 · 静态安全扫描 · 绝不盲目编译"]
    end

    subgraph Engine["Memory Collider"]
        R["collider retro\n认知差分 & 四象限准入分诊"]
        Y["collider synthesize\n跨 ≥2 项目图谱方法论提纯"]
        C["collider collide / audit\n真实摩擦 + 上游三方碰撞"]
        X["collider subgraph\n脱敏 OKF 子图导出 & 同伴差分"]
    end

    subgraph Targets["统一事务编译（支持一键 rollback）"]
        K["canonical/ 单一真源"]
        T["Claude Code · Agents Standard\nAGENTS.md · Cursor · Nowledge Mem"]
    end

    G & S --> R
    B --> R
    G --> Y
    S & B --> C
    G & B --> X
    R & Y & C --> K --> T
```

---

## 核心能力

### 1. 外部标尺认知对撞与准入分诊（`collider retro`）
把你最近真实的会话（**明确包含零报错的顺畅日常会话**）与图谱上下文，对照外部高标准方法论包（如 `superpowers`、`trailofbits/skills`、`mattpocock/skills`）做有证据的认知差分：
- **绝不批量灌装外部包**：以 `role: benchmark` 接入只读参考池，先对每个外部 skill 做四象限分诊（`already_internalized` 已内化 / `high_value_gap_pilot` 高价值试点 / `heavy_needs_adaptation` 过重需改造 / `not_applicable` 不适用），只把真正有认知增益的极少数推进 `pilot → active`。
- **Anti-Fluff 硬门禁**：每条差距必须同时给出本地真实会话/社区引用与外部基准逐字锚点，没有真实差距时宁可输出安静报告，绝不凑空话。
- **结构化升级建议**：反复靠散文提醒仍会违背的规则，直接建议升级成 `lint`、`test` 或校验脚本，而不是继续堆提示词。

### 2. 图谱级跨项目方法论提纯（`collider synthesize`）
不再做低保真的单条记忆扁平抓取，直接消费 Nowledge Mem 的 `communities`、`crystals` 与 `bridge nodes`：
- 仅将**跨越 ≥2 个独立项目/社区**反复出现的同构工程原则提炼为全局 skill。
- 内置**可移植性与作用域隔离闸门**：自动拦截单项目私有路径、Bundle ID、色值、专属 API 等项目细节，防止污染全局配置，并把单项目规则路由回 `project:<id>`。

### 3. 子图知识包交换（`collider subgraph`）
- `collider subgraph export`：按社区、标签或实体切片导出自包含的匿名化 OKF 知识包（强制经过 L1/L2 脱敏与公共卫生检查），加 `--adapters` 同步生成 `.claude/skills`、`.cursor/rules`、`AGENTS.md` 多端适配器。
- `collider subgraph diff`：先对外部同伴 OKF 包做静态安全扫描，再与本地图谱和 canonical skill 对比，识别缺失的高价值流程、已覆盖实践与环境冲突。

### 4. 摩擦护栏、规则审计与事务多端编译（`collide` / `audit` / `apply` / `rollback`）
- **六源会话轨迹**：Nowledge Mem、Claude Code、opencode、Cursor、Devin CLI、omp，按 Session UUID 去重合并；opencode / devin / omp 直接读取结构化工具失败事实。
- **规则审计闭环**：`collider audit` 裁决每条规则的 `compliant / violated / unobserved`（自动尊重 `disable-model-invocation: true` 手动触发技能，不误伤、不误剪）。
- **四端事务编译与一键回滚**：详见 [四端编译契约](docs/reference.zh.md#四端编译契约)，`canonical/` 与全部目标端共享同一个 `history/<stamp>/manifest.json`，`collider rollback <stamp>` 一次撤干净。

---

## 生态定位与边界

| 层级 | 负责方 | 核心职责 | 不做什么 |
|---|---|---|---|
| **记忆与知识图谱** | Nowledge Mem（或同类本地记忆库） | 会话采集、实体/关系图谱、社区聚类、晶体沉淀 | 外部方法论对撞、多端编译与事务回滚 |
| **记忆价值激活与对撞** | **Memory Collider** | 图谱跨项目提炼、外部标尺 `retro` 认知差分、Subgraph OKF 交换、上游三方演进、事务多端编译 | 原始记忆存储、实时拦截工具调用 |
| **执行运行时** | Claude Code / Cursor / Codex / OpenCode / OMP / Alma | 会话执行、上下文加载、运行时 Hook | 跨端规则生命周期治理与外部基准分诊 |

---

## 快速开始

### 安装

```bash
# macOS (Homebrew)
brew install --cask johnwangggg/tap/memory-collider

# 或从源码构建（Go 1.24+，纯 Go 零 CGO）
go build -o bin/collider ./cmd/collider
```

### 5 分钟跑通首轮认知对撞

```bash
# 1. 初始化 ~/.memory-collider（0700）并做环境自检
collider init
collider doctor

# 2. 在 ~/.memory-collider/config.yaml 里挂一个外部高标基准包（role: benchmark 绝不批量编译到代理端）
# upstreams:
#   - name: superpowers
#     type: git
#     role: benchmark
#     url: https://github.com/obra/superpowers.git
#     ref: main
#     paths: ["skills/"]

# 3. 拉取上游并自动执行静态安全扫描
collider sync

# 4. 对照外部基准跑一次工作流复盘与四象限分诊
collider retro --upstream superpowers --space default --days 7 --out retro.md

# 5. 从 Nowledge Mem 图谱跨项目提炼可复用原则
collider synthesize --space default --min-projects 2 --out synthesis.md

# 6. 审查后统一事务落盘；任何时候都可以一键回滚
collider apply latest
collider rollback <stamp>
```

全部命令、配置字段与四端目标规格见 [Go CLI 详细参考](docs/reference.zh.md#go-cli-详细参考)。

### 真实输出长什么样？

不同于泛泛的 AI 总结，`collider retro` 会把外部包里的每个 skill 明确分诊，只针对有本地真实证据的盲区给出试点建议（完整脱敏样例见 [docs/examples/sample-outputs.md](docs/examples/sample-outputs.md)）：

```markdown
# Upstream Pack Onboarding Triage (`superpowers`)
- Sessions analyzed: 13 (13 smooth / zero-error)
- External benchmarks: 15 scanned, 15 clean
- Redaction: 1 sensitive span(s) masked before LLM call

- `test-driven-development` -> `high_value_gap_pilot`: 顺序是「改完→跑红→补测试」，试点成本低且可产出可复核的改前失败证据。
- `systematic-debugging`    -> `already_internalized`: 故障已按层定位并逐项验证，无需重复灌装。
- `executing-plans`         -> `heavy_needs_adaptation`: 绑定外部脚本与 ledger，直接照搬会与现有仓库约定冲突。
- `diagnosing-superpowers`  -> `not_applicable`: 仅面向 benchmark 自身的上游 bug report。
```

---

## 默认安全与工程底线

Memory Collider 默认 **local-first、fail-closed**，完整列表见 [关键不变量](docs/reference.zh.md#关键不变量)：

- **隐私硬门禁**：`privacy_spaces` 与未知项目默认拒读；任何远端 LLM 请求发出前强制执行 L1/L2 密钥与高熵脱敏。
- **上游安全扫描**：任何外部仓库或 OKF 包在被模型读取前，先由静态扫描器拦截隐藏 Unicode、管道执行、密钥外泄、提示注入与未审提权。
- **防幻觉与防膨胀**：机器补丁仅允许白名单 `patch_ops` 原语；每条引用必须逐字命中真实线程；`<!-- memory-collider:preserve -->` 与 `## Local Overrides` 保护区只增不改。
- **原子事务与预算硬闸**：双层乐观锁 + 单 `manifest.json` 原子回滚；`max_tokens_per_run` 与美元成本帽在发请求前核算，超限即中止。
- **严格契约**：`--json` 保证 stdout 仅输出单个 JSON 文档，阻断/拒绝态统一返回退出码 `2`。

---

## 文档导航与验证

| 文档 | 说明 |
|---|---|
| [docs/NORTH_STAR.md](docs/NORTH_STAR.md) | 产品愿景、三层记忆价值模型与架构边界 |
| [docs/ROADMAP.md](docs/ROADMAP.md) | 里程碑状态与工作队列 |
| [docs/examples/sample-outputs.md](docs/examples/sample-outputs.md) | 脱敏后的 `retro` 与 `synthesize` 真实输出样例 |
| [docs/reference.zh.md](docs/reference.zh.md) / [reference.en.md](docs/reference.en.md) | CLI 完整参考、四端编译契约与关键不变量 |
| [AGENTS.md](AGENTS.md) | 编码代理执行护栏与验证门禁 |
| [CONTRIBUTING.md](CONTRIBUTING.md) · [SECURITY.md](SECURITY.md) | 贡献指南与安全披露流程 |

本地完整验证：

```bash
make check                      # gofmt, go vet, go test, phase0 unittest, -race, collider eval
make cross                      # linux/darwin/windows 交叉编译
./scripts/check_public_hygiene.sh
```

## License

[MIT](LICENSE)
