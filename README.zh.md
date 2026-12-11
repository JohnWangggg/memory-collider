<div align="center">

<img src="docs/assets/logo.svg" alt="Memory Collider" width="112" height="112" />

<h1>Memory Collider</h1>

<p><strong>打破个人记忆的局部最优陷阱。</strong><br/>
不做第二套记忆库、不做盲目批量灌装的 Skill 商店、也不做纯向内看的 AI 复盘提示词——而是一个<strong>基于真实证据的外部方法论对撞机</strong>：将经过静态安全扫描的外部顶级方法论包，与你的本地规则和真实工作轨迹做硬对撞，坚持 Fail-closed 隐私门禁与一键事务回滚。</p>

<p>
  <a href="https://github.com/JohnWangggg/memory-collider/actions/workflows/ci.yml"><img src="https://github.com/JohnWangggg/memory-collider/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://github.com/JohnWangggg/memory-collider/releases"><img src="https://img.shields.io/github/v/release/JohnWangggg/memory-collider" alt="Release" /></a>
  <img src="https://img.shields.io/badge/go-1.27.5%2B-00ADD8?logo=go&logoColor=white" alt="Go 1.27.5+" />
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="MIT License" /></a>
  <a href="CONTRIBUTING.md"><img src="https://img.shields.io/badge/PRs-welcome-brightgreen.svg" alt="PRs Welcome" /></a>
</p>

<p>
  <a href="README.md">English</a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="docs/NORTH_STAR.md">设计愿景</a> ·
  <a href="docs/ROADMAP.md">路线图</a> ·
  <a href="docs/reference.zh.md">参考手册</a> ·
  <a href="CHANGELOG.md">变更日志</a>
</p>

</div>

---

## 为什么做 Memory Collider？

只向内看自己过去的工具（**Nowledge Mem** 的后台规则/技能自复盘、**`deja-vu`** 本地会话检索、**Claude Code** auto-memory、**Cursor Rules**，或把对话直接贴给普通 AI 复盘）很擅长记录历史，但天然无法走出自己的盲区，只会不断强化「没报错但低效」的既有习惯。另一方面，一口气往 Agent 里塞进四五十个社区 `SKILL.md`，又会严重撑爆上下文、与本地工具链打架。

| 维度 | 纯向内记忆与自复盘 | 盲目批量灌装外部 Skill 包 | **Memory Collider** |
|---|---|---|---|
| **打破局部最优陷阱** | 持续强化既有旧习惯与盲区 | 不看适配度直接硬塞外部散文 | 将**外部顶级方法论包**与你的**真实工作轨迹和本地规则**硬对撞 |
| **上下文克制** | 总结个人旧笔记 | 几十个冗余/不相关技能撑爆上下文 | **四桶渐进式分拣**：自动挡掉 `already_internalized` 与 `not_applicable`，只试点真缺口 |
| **上游感知进化** | 无上游方法论联动 | 下次更新直接覆盖本地改造 | **上游 × 本地覆盖 × 真实轨迹**三路进化，严守 `## Local Overrides` 保护区 |
| **证据与安全** | 散文难校验，隐私依赖宿主 | 外部不可信文本直接进提示词 | 模型读取前**强制静态安全扫描**、逐字证据校验、L1/L2 脱敏与 Fail-closed 隐私门禁 |
| **写入与回滚** | 静默追加或手工粘贴 | 文件散落各端、难以撤回 | 人工审查后**多端统一事务 `apply`** + 单 stamp 一键原子 `rollback` |

Memory Collider 坚持克制且高杠杆的「向外 × 向内」闭环：**把外部高手包以只读基准池接入（`sync` + 静态安全扫描）→ 结合真实轨迹跑四桶分拣与认知差分（`retro --upstream`）→ 仅将证实有增益的极少数推进试点与三路进化（`adopt` / `collide` / `apply`），随时一键 `rollback`**。完整定位与实证教训见 [设计愿景](docs/NORTH_STAR.md) 与 [路线图](docs/ROADMAP.md)。

---

## 工作原理

```mermaid
flowchart LR
    subgraph Outward["外部方法论（只读基准池）"]
        U["精选外部 Skill 包与同伴 OKF 包\n（superpowers · trailofbits · golang-skills · OKF）\n进入模型前强制静态安全扫描"]
    end

    subgraph Inward["你的真实工作上下文（Fail-Closed + L1/L2 脱敏）"]
        T["跨工具本地轨迹\n（Claude Code · OpenCode · Cursor · Devin · OMP）"]
        G["Nowledge Mem 知识图谱（可选高阶增强）\n（communities · crystals · bridges）"]
        L["托管 Canonical Skills 与 Local Overrides"]
    end

    subgraph Core["Memory Collider 核心引擎"]
        Triage["四桶包分拣与认知差分\n（collider retro --upstream <pack>）\nalready_internalized · high_value_gap_pilot\nheavy_needs_adaptation · not_applicable"]
        Evolve["三路进化与多端事务编译\n（collider adopt / collide / apply / rollback）\n上游 × 本地覆盖 × 真实轨迹\n+ Subgraph OKF 跨端适配器"]
    end

    U & T & G --> Triage
    Triage -. "仅人审通过的极少数进入试点" .-> Evolve
    L --> Evolve
```

---

## 快速开始

### 安装

```bash
# macOS（Homebrew Cask，安装后命令为 `collider`）
brew install --cask johnwangggg/tap/memory-collider

# 或从源码构建（Go 1.27.5+，纯 Go 零 CGO）
CGO_ENABLED=0 go build -o bin/collider ./cmd/collider

# 验证安装
collider --version   # 或 ./bin/collider --version
```

`linux` / `darwin` / `windows`（`amd64` 与 `arm64`）预编译包及 `checksums.txt` 也可从 [GitHub Releases](https://github.com/JohnWangggg/memory-collider/releases) 直接下载。

### 三步跑通外部方法论对撞

```bash
# 1. 初始化 ~/.memory-collider（0700）并做环境与网关自检
collider init
collider doctor

# 2. 在 config.yaml 中以 role: benchmark 订阅外部高手包，拉取并自动执行静态安全扫描
collider sync

# 3. 对照最近 7 天的真实轨迹（+ 可选 Nowledge Mem 图谱）跑四桶分拣与认知差分
collider retro --upstream superpowers --space default --days 7 --out retro-superpowers.md

# 4. 仅收编筛出的 high_value_gap_pilot 试点技能，并用三路碰撞 + 事务回滚持续进化
collider adopt ~/.memory-collider/cache/bases/superpowers/test-driven-development
collider collide --days 7 --space default
collider apply latest
collider rollback <stamp>
```

<details>
<summary><strong>跨项目图谱提纯、Subgraph OKF 与零配置本地预览工具</strong></summary>

```bash
# 从 Nowledge Mem 知识图谱跨项目提炼可复用原则（>=2 个独立项目）
collider synthesize --space default --min-projects 2 --out synthesis.md

# 导出脱敏领域 Subgraph OKF 包（可附带多端适配器）并与同伴知识包做差分
collider subgraph export --space default --community storage --out ./bundle --adapters
collider subgraph diff ./peer-bundle --space default --out diff.md

# 轻量零配置本地预览辅助模式（无需 config.yaml，0 持久写入）
collider retro --input ./notes/session-export.txt --json
collider retro --current-project --source opencode --json
```

</details>

全部命令、配置字段与四端目标规格见 [Go CLI 详细参考](docs/reference.zh.md#go-cli-详细参考)。

### 真实输出长什么样？

无需盲装几十个外部技能，`collider retro --upstream <pack>` 会把上游包里的每个技能对照你的真实工作证据分进四个桶，同时只输出有逐字证据支撑的工作流盲区与结构化升级建议。完整脱敏样例（含 `synthesize`）见 [docs/examples/sample-outputs.md](docs/examples/sample-outputs.md)。

```markdown
# Upstream Pack Onboarding Triage (`superpowers`)

- Sessions analyzed: 13 (13 smooth / zero-error)
- External benchmarks: 15 scanned, 15 clean
- Redaction: 1 sensitive span(s) masked before LLM call

## Upstream Pack Onboarding Triage

- `brainstorming` -> `high_value_gap_pilot`: Design comparison and implementation are compressed into one turn with no reviewable design doc; low-cost pilot candidate.
- `test-driven-development` -> `high_value_gap_pilot`: Coverage grows, but the order is "edit code -> patch failing tests"; piloting red-green-refactor yields pre-change failure proof.
- `systematic-debugging` -> `already_internalized`: Failures are already diagnosed layer-by-layer with post-fix verification rather than guesswork.
- `executing-plans` -> `heavy_needs_adaptation`: Assumes custom workspace ledger scripts that duplicate existing repo conventions.
- `diagnosing-superpowers` -> `not_applicable`: Targets upstream bug-report transcripts specific to the benchmark pack itself.

## Structural Escalation Candidates

- `project:repo-cli` -> escalate to `lint`: Add a repo-level CI lint check instead of repeating prose reminders.

## Optional Follow-Up Actions

- **pilot_benchmark** `test-driven-development` (`collider adopt superpowers/test-driven-development`)
```

---

## 核心能力

### 1. 外部包订阅、静态安全扫描与四桶渐进式分拣（`sync` + `retro --upstream`）
- **绝不批量灌装外部包**：支持 `git`、`local_dir`、`raw_url`、`okf` 四种上游源，以 `role: benchmark` 接入只读参考池。
- **强制静态安全扫描**：任何外部技能在进入模型前均通过 `internal/upstream/scan.go`（拦截隐藏 Unicode、管道执行、密钥外泄、提示注入与未审提权），同时在只读基准解析中兼容社区 `SKILL.md` 常见的嵌套 YAML `metadata`。
- **四桶渐进漏斗**：对照你的真实会话（包含零报错的顺畅会话）把每个外部技能分为 `already_internalized` / `high_value_gap_pilot` / `heavy_needs_adaptation` / `not_applicable`，全量附带逐字证据与 Anti-Fluff 校验门禁。
- **结构化升级梯**：反复靠散文提醒仍会违背的规则，直接建议升级为 **Architecture → Types → Lint → Test → Prose Rule**，而不是继续堆提示词。

### 2. 上游感知的三路进化与四端事务编译（`collide` / `adopt` / `apply` / `rollback`）
- **三路对撞（`上游 × 本地覆盖 × 真实轨迹`）**：支持 6 类轨迹源（Nowledge Mem、Claude Code、OpenCode、Cursor、Devin CLI、OMP），按 UUID 自动去重并保留结构化工具报错信号；上游升级时完整保护 `<!-- memory-collider:preserve -->` 与 `## Local Overrides` 本地改造区。
- **四端事务编译与一键回滚**：详见 [四端编译契约](docs/reference.zh.md#四端编译契约)，`canonical/` 与全部目标端（`.claude/skills`、`.agents/skills`、`.cursor/rules`、`AGENTS.md`、Nowledge Mem MCP）共享同一个 `history/<stamp>/manifest.json` 原子回滚，并严守 `disable-model-invocation: true` 手动触发语义。

### 3. 跨项目图谱提纯与 Subgraph OKF 跨端适配器（`synthesize` + `subgraph`）
- **Nowledge Mem 高阶图谱增强（`collider synthesize`）**：可选消费 `communities`、`crystals` 与 `bridges`，仅将跨越 ≥2 个独立项目的同构工程原则提炼为全局 skill，并严格隔离单项目私有细节。
- **Subgraph OKF 知识包交换（`collider subgraph`）**：按领域切片导出经过脱敏与公共卫生门禁校验的 OKF 包（支持 `--adapters` 直接编出多端适配器），并在引入同伴知识包前先静态扫描再与本地图谱和 canonical skill 做差分。

---

## 生态定位与边界

| 层级 | 负责方 | 核心职责 | 不做什么 |
|---|---|---|---|
| **长期知识图谱** | Nowledge Mem（可选高阶增强） | 跨应用采集、实体/关系图谱、社区聚类、晶体沉淀、工作记忆、向内自复盘草稿 | 外部方法论对撞、四桶包分拣、上游三路合并、多端事务编译与回滚 |
| **本地原始会话索引** | 本地轨迹存储 / `deja-vu`（可选输入） | 本地会话高速检索、代码行溯源、提交前恢复、Agent 交接 | 外部方法论对撞、外部包安全扫描、证据门禁的技能进化 |
| **外部方法论对撞机** | **Memory Collider** | 多源上游订阅与静态安全扫描、**四桶包分拣**、**上游 × 本地 × 轨迹三路进化**、**Subgraph OKF** 导出/差分、Fail-closed 隐私脱敏与多端事务编译/回滚 | 与原始记忆库竞争、脱离外部基准的泛化自复盘、无审查批量装包 |
| **执行运行时** | Claude Code / Cursor / Codex / OpenCode / OMP / Alma | 会话执行、原生自动记忆、仓库级规则加载 | 跨端 canonical 生命周期治理与外部基准分拣 |

---

## 默认安全与工程底线

Memory Collider 默认 **local-first、fail-closed**，完整契约见 [关键不变量](docs/reference.zh.md#关键不变量)：

- **上游静态安全扫描**：任何外部仓库或 OKF 包在被模型读取前，先由静态扫描器拦截隐藏 Unicode、管道执行、密钥外泄、提示注入与未审提权；可执行脚本必须显式配置 `allow_scripts` 才允许编译。
- **Fail-closed 隐私门禁与 L1/L2 脱敏**：`privacy_spaces` 强制锁定本地模型，新项目首次出境前必须显式确认（`local` / `remote`），任何远端 LLM 请求或 MCP 返回前强制执行 L1/L2 密钥与高熵脱敏。
- **防幻觉与防膨胀**：机器补丁仅允许白名单结构化 `patch_ops` 原语并做逐字引语校验；`<!-- memory-collider:preserve -->` 与 `## Local Overrides` 保护区只增不改。
- **原子事务与预算硬闸**：双层乐观锁 + 单 `history/<stamp>/manifest.json` 原子回滚；`max_tokens_per_run` 与 `max_remote_cost_usd` 在发请求前核算，超限即中止。
- **严格 CLI 契约**：`--json` 保证 stdout 仅输出单个 JSON 文档，阻断/拒绝态统一返回退出码 `2`。

---

## 文档导航与验证

| 文档 | 说明 |
|---|---|
| [docs/NORTH_STAR.md](docs/NORTH_STAR.md) | `v0.7` 产品愿景、外部方法论对撞主线、能力分层与架构边界 |
| [docs/ROADMAP.md](docs/ROADMAP.md) | `v0.7` P0/P1/P2 外部对撞里程碑、冻结轨道与已实证放弃方向 |
| [docs/examples/sample-outputs.md](docs/examples/sample-outputs.md) | 脱敏后的 `retro --upstream` 分拣与 `synthesize` 真实输出样例 |
| [docs/reference.zh.md](docs/reference.zh.md) · [docs/reference.en.md](docs/reference.en.md) | CLI 完整参考、四端编译契约与关键不变量 |
| [AGENTS.md](AGENTS.md) | 编码代理执行护栏、停机红线与验证门禁 |
| [CONTRIBUTING.md](CONTRIBUTING.md) · [SECURITY.md](SECURITY.md) | 贡献指南与安全披露流程 |

本地完整验证：

```bash
make check                      # gofmt, go vet, go test, phase0 unittest, -race, collider eval
make cross                      # linux/darwin/windows 交叉编译
./scripts/check_public_hygiene.sh
```

## License

基于 [MIT License](LICENSE) 开源。
