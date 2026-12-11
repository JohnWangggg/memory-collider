<div align="center">

<img src="docs/assets/logo.svg" alt="Memory Collider" width="112" height="112" />

<h1>Memory Collider</h1>

<p><strong>别再往 Agent 里盲塞四五十个外部 Skill 撑爆上下文，也别让纯向内自复盘不断强化自己的盲区。</strong><br/>
Memory Collider 对真实社区 <code>SKILL.md</code> 包做静态安全扫描，拿它们与你的 Claude Code / Cursor / OpenCode / Codex 真实工作轨迹硬对撞，直接告诉你<strong>真正补盲区、值得试点的那 2–3 个技能是谁</strong>——并自带 Fail-closed 隐私门禁、上游更新时的 <code>## Local Overrides</code> 保护与一键事务回滚。</p>

<p>
  <a href="https://github.com/JohnWangggg/memory-collider/actions/workflows/ci.yml"><img src="https://github.com/JohnWangggg/memory-collider/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://github.com/JohnWangggg/memory-collider/releases"><img src="https://img.shields.io/github/v/release/JohnWangggg/memory-collider" alt="Release" /></a>
  <img src="https://img.shields.io/badge/go-1.27.5%2B-00ADD8?logo=go&logoColor=white" alt="Go 1.27.5+" />
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="MIT License" /></a>
  <a href="CONTRIBUTING.md"><img src="https://img.shields.io/badge/PRs-welcome-brightgreen.svg" alt="PRs Welcome" /></a>
</p>

<p>
  <a href="README.md">English</a> ·
  <a href="#30-秒看真实效果">看输出样例</a> ·
  <a href="#2-分钟跑通第一撞">2 分钟上手</a> ·
  <a href="#实测兼容的社区-skill-包与宿主">实测社区包</a> ·
  <a href="docs/reference.zh.md#go-cli-详细参考">CLI 手册</a> ·
  <a href="docs/NORTH_STAR.md">设计愿景</a>
</p>

</div>

---

## 你一定遇到过这 3 个痛点

1. **Star 了五六个社区 Skill 仓库（上百个 `SKILL.md`），装还是不装？** 一股脑全塞进 `.claude/skills` 或 `.cursor/rules`，上下文直接爆炸、规则互相打架；不装又一直在收藏夹里吃灰。
2. **纯向内看的记忆/自复盘跳不出自己的盲区。** Auto-memory、本地会话检索（`deja-vu`）或把记录直接贴给 AI 复盘，都只在你**自己的过去**里打转，越总结越容易强化「没报错但其实低效」的旧习惯。
3. **改了半天的本地规则，上游一更新全被覆盖。** 你把社区 skill 改顺手以贴合自己项目约束，下次 `git pull` 一同步，本地改造直接没了。

---

## 30 秒看真实效果

把任意外部技能包作为**只读参照池（`role: benchmark`）**接入，不批量安装，直接拿它和你的真实近期会话对撞：

```text
$ collider retro --upstream superpowers --space default --days 7

Scanned 15 external skills (15 clean, 0 quarantined) · 13 real sessions (13 smooth / zero-error)
Redaction: 1 sensitive span masked before LLM call

4-Bucket Pack Triage（四桶分拣结果）:
  PILOT NOW（high_value_gap_pilot · 值得立刻小范围试点）
    • test-driven-development  — 总是先改代码再补修挂掉的测试；试点红绿重构可拿到改动前失败证明
    • brainstorming            — 设计权衡与写代码被压缩进同一轮，缺少可评审设计文档

  ALREADY INTERNALIZED（已内化 · 跳过以节省上下文）
    • systematic-debugging     — 排障已习惯分层定位并附带修复后实测验证
    • verification-before-completion

  NEEDS ADAPTATION（heavy_needs_adaptation · 较重需适配）
    • executing-plans          — 假设特定工作区账本脚本，与本地仓库约定重叠

  NOT APPLICABLE（不适用 · 直接跳过）
    • diagnosing-superpowers   — 仅针对该上游包自身的 bug 报告场景

Structural Escalation（结构化升级建议）:
  • project:repo-cli -> escalate to lint（加仓库级 CI lint 检查，别反复靠散文规则提醒）

下一步（只精准收编你认可的那 1 个盲区技能）:
  $ collider adopt superpowers/test-driven-development
```

> 完整脱敏版 Markdown 报告（含逐字本地证据引用与跨项目 `synthesize` 样例）见 [docs/examples/sample-outputs.md](docs/examples/sample-outputs.md)。

---

## 2 分钟跑通第一撞

**不强依赖 Nowledge Mem**——开箱直接读取本机 Claude Code、Cursor、OpenCode、Devin CLI、OMP 会话轨迹（Nowledge Mem 作为可选的高阶图谱增强）。

### 1. 安装

```bash
# macOS（Homebrew Cask，自动安装 `collider` 命令）
brew install --cask johnwangggg/tap/memory-collider

# 或源码构建（Go 1.27.5+，纯 Go 零 CGO）
CGO_ENABLED=0 go build -o bin/collider ./cmd/collider

collider --version
```

[GitHub Releases](https://github.com/JohnWangggg/memory-collider/releases) 同时提供 `linux` / `darwin` / `windows`（`amd64` / `arm64`）预编译包与 `checksums.txt`。

### 2. 初始化并订阅只读外部基准包

```bash
collider init
```

在 `~/.memory-collider/config.yaml` 中添加任意社区包（设为 `role: benchmark`，只读对比、绝不批量灌装）并配置你的本地或远端 LLM `gateways`：

```yaml
upstreams:
  - name: superpowers
    type: git
    role: benchmark
    url: https://github.com/obra/superpowers.git
    ref: main
    paths: ["skills/"]

  - name: golang-skills
    type: git
    role: benchmark
    url: https://github.com/samber/cc-skills-golang.git
    ref: main
    paths: ["skills/"]
```

先做一次零 token、零宿主写入的环境体检：

```bash
collider doctor
```

### 3. 安全扫描、四桶对撞、精准试点与随时回滚

```bash
# 1. 拉取外部包并强制静态安全扫描（任何文本进入模型前先过安检）
collider sync

# 2. 对照你的真实工作轨迹跑四桶分拣（40+ 技能大包自动按 <=16 技能分批，不超预算）
collider retro --upstream superpowers --days 7 --out retro-superpowers.md

# 3. 只收编真正补盲区的 1 个技能（遇嵌套 YAML metadata 的社区包可加 --normalize-metadata）
collider adopt superpowers/test-driven-development

# 4. 上游更新时安全三路合并（保护 ## Local Overrides / ## 本地覆盖），不满意一键回滚
collider collide --days 7
collider apply latest
collider rollback <stamp>
```

<details>
<summary><strong>进阶玩法：跨项目图谱提纯、Subgraph OKF 同伴交换与零配置本地预览</strong></summary>

```bash
# 消费 Nowledge Mem 高阶图谱，提纯跨越 ≥2 独立项目的通用工程原则
collider synthesize --space default --min-projects 2 --out synthesis.md

# 导出脱敏领域 Subgraph OKF 知识包（可选携带匹配技能与多端适配器）
collider subgraph export --space default --community storage --include-skills --adapters --out ./bundle

# 先静态扫描再将同伴 OKF 包与本地图谱、canonical 技能做差分
collider subgraph diff ./peer-bundle --space default --out diff.md

# 轻量零配置本地预览辅助模式（无需 config.yaml，0 持久写入）
collider retro --input ./notes/session-export.txt --json
collider retro --current-project --source opencode --json
```

</details>

全部命令、配置字段与四端目标规格见 [Go CLI 详细参考](docs/reference.zh.md#go-cli-详细参考)。

---

## 实测兼容的社区 Skill 包与宿主

已在 `v0.7.0` 全量端到端实测通过——兼容真实社区包常见的 YAML frontmatter 写法、0 静默误丢，且进入模型前强制通过静态安全扫描：

| 社区 Skill 包 | 实测亮点 |
|---|---|
| [obra/superpowers](https://github.com/obra/superpowers) | TDD、头脑风暴、系统排障、规划工作流四桶分拣实测 |
| [anthropics/skills](https://github.com/anthropics/skills) | 官方参考技能包安全扫描与四桶分拣 |
| [trailofbits/skills](https://github.com/trailofbits/skills) | 多插件目录稀疏拉取（`differential-review`、`sharp-edges`、`variant-analysis` 等） |
| [samber/cc-skills-golang](https://github.com/samber/cc-skills-golang) | 兼容嵌套 YAML `metadata`；**46 个技能自动按 ≤16 技能分批**稳跑在预算内 |
| [mattpocock/skills](https://github.com/mattpocock/skills) | TypeScript 与工程流实战技能包 |
| [twostraws/SwiftUI-Agent-Skill](https://github.com/twostraws/SwiftUI-Agent-Skill) | SwiftUI 最佳实践技能包兼容实测 |

- **只读轨迹输入：** Claude Code · Cursor · OpenCode · Devin CLI · OMP · Nowledge Mem（可选高阶图谱增强）
- **事务编译目标（单清单一键回滚）：** `.claude/skills` · `.agents/skills`（Codex / 跨宿主标准）· `.cursor/rules` · `AGENTS.md` · Nowledge Mem MCP

---

## 与纯向内自复盘、批量装 Skill 包有什么区别？

| 维度 | 纯向内记忆与自复盘 | 盲目批量灌装外部 Skill 包 | **Memory Collider** |
|---|---|---|---|
| **打破盲区** | 持续强化既有旧习惯与盲区 | 不看适配度直接硬塞外部散文 | 将**外部顶级方法论包**与你的**真实工作轨迹和本地规则**硬对撞 |
| **上下文纪律** | 汇总过往笔记 | 几十条冗余或无关规则撑爆上下文 | **四桶渐进式分拣**：自动筛掉 `already_internalized` 与 `not_applicable`，只试点已证实缺口 |
| **上游版本演进** | 无外部基准感知 | 下次同步直接覆盖你的本地约束 | **上游 × 本地覆盖 × 真实轨迹**三路进化，严密保护 `## Local Overrides` |
| **证据与安全** | 未经核验散文或绑死单一宿主 | 未经审计的第三方指令直接进上下文 | 进入模型前**强制静态安全扫描**、逐字证据门禁、L1/L2 脱敏、Fail-closed 隐私拦截 |
| **写入与回滚** | 静默追加或手工改文件 | 散落多目录难以撤回 | **人工审阅后跨端事务 `apply`** + 单时间戳原子 `rollback` |

---

## 工作原理

```mermaid
flowchart LR
    subgraph Outward["外部顶级方法论（只读基准池）"]
        U["精选 Skill 包 & 同伴 OKF 知识包\n(superpowers, trailofbits, golang-skills, OKF)\n进入任何模型前先强制静态安全扫描"]
    end

    subgraph Inward["你的真实工作上下文（Fail-closed & L1/L2 脱敏）"]
        T["跨工具本地真实轨迹\n(Claude Code · OpenCode · Cursor · Devin · OMP)"]
        G["Nowledge Mem 图谱（可选高阶增强）\n(communities · crystals · bridges)"]
        L["Canonical 技能与本地覆盖区"]
    end

    subgraph Core["Memory Collider 对撞引擎"]
        Triage["四桶渐进式分拣与认知差分\n(collider retro --upstream <pack>)\nalready_internalized · high_value_gap_pilot\nheavy_needs_adaptation · not_applicable"]
        Evolve["上游感知三路进化与多端事务编译\n(collider adopt / collide / apply / rollback)\n上游 × 本地覆盖 × 真实轨迹\n+ Subgraph OKF 跨端适配器"]
    end

    U & T & G --> Triage
    Triage -. "仅人审通过的试点项进入进化" .-> Evolve
    L --> Evolve
```

### 核心能力

1. **外部包订阅、静态安全扫描与四桶渐进式分拣（`sync` + `retro --upstream`）**
   - 支持 `git`、`local_dir`、`raw_url`、`okf` 四种上游源，以 `role: benchmark` 接入只读参照池（绝不批量灌装）。
   - 进入模型前强制过 `internal/upstream/scan.go`（拦截隐藏 Unicode、管道执行、密钥外泄、提示注入与未审提权），同时在只读基准解析中兼容社区 `SKILL.md` 常见的嵌套 YAML `metadata`。
   - 40+ 技能大包自动分批并经去重与 Anti-Fluff 门禁输出；对反复靠散文提醒仍会违背的规则，直接建议沿 **Architecture → Types → Lint → Test → Prose Rule** 结构化升级。
2. **上游感知的三路进化与四端事务编译（`adopt` / `collide` / `apply` / `rollback`）**
   - 支持 6 类轨迹源（含 UUID 自动去重与结构化工具报错信号）；上游升级时完整保护 `<!-- memory-collider:preserve -->`、`## Local Overrides` 与 `## 本地覆盖` 保护区。
   - 按 [四端编译契约](docs/reference.zh.md#四端编译契约) 事务编译，全部目标端与 `canonical/` 共享同一个 `history/<stamp>/manifest.json` 原子回滚，并严守 `disable-model-invocation: true` 手动触发语义。
3. **跨项目图谱提纯与 Subgraph OKF 知识包交换（`synthesize` + `subgraph`）**
   - 可选消费 Nowledge Mem `communities`、`crystals`、`bridges`，仅提炼跨越 ≥2 独立项目的同构工程原则并隔离私有细节。
   - 导出经过脱敏与公共卫生硬门校验的 **Subgraph OKF** 包（支持 `--include-skills`、`--adapters`），并在引入同伴包前先静态扫描再做本地差分。

---

## 默认安全与工程底线

Memory Collider 默认 **local-first、fail-closed**，完整契约见 [关键不变量](docs/reference.zh.md#关键不变量)：

- **上游强制静态安全扫描**：任何外部仓库或 OKF 包进入模型前均先过静态扫描；含可执行脚本须显式开启 `allow_scripts` 审批。
- **Fail-closed 隐私门禁与 L1/L2 脱敏**：`privacy_spaces` 锁死本地模型；新项目首次出现强制确认 `local` / `remote`；任何远端模型请求或 MCP 返回前必过 L1/L2 密钥与高熵串脱敏。
- **防幻觉与防膨胀**：机器补丁仅允许白名单结构化 `patch_ops` 原语并做逐字引语校验；本地保护区只增不改。
- **原子事务与预算硬闸**：双层乐观锁 + 单 `history/<stamp>/manifest.json` 原子回滚；`max_tokens_per_run` 与 `max_remote_cost_usd` 在发请求前核算，超限即中止。
- **严格 CLI 契约**：`--json` 保证 stdout 仅输出单个 JSON 文档，阻断/拒绝态统一返回退出码 `2`。

<details>
<summary><strong>生态定位与边界（与 Nowledge Mem、deja-vu 及各编码宿主的分工）</strong></summary>

| 层级 | 负责方 | 核心职责 | 不做什么 |
|---|---|---|---|
| **长期知识图谱** | Nowledge Mem（可选高阶增强） | 跨应用采集、实体/关系图谱、社区聚类、晶体沉淀、工作记忆、向内自复盘草稿 | 外部方法论对撞、四桶包分拣、上游三路合并、多端事务编译与回滚 |
| **本地原始会话索引** | 本地轨迹存储 / `deja-vu`（可选输入） | 本地会话高速检索、代码行溯源、提交前恢复、Agent 交接 | 外部方法论对撞、外部包安全扫描、证据门禁的技能进化 |
| **外部方法论对撞机** | **Memory Collider** | 多源上游订阅与静态安全扫描、**四桶包分拣**、**上游 × 本地 × 轨迹三路进化**、**Subgraph OKF** 导出/差分、Fail-closed 隐私脱敏与多端事务编译/回滚 | 与原始记忆库竞争、脱离外部基准的泛化自复盘、无审查批量装包 |
| **执行运行时** | Claude Code / Cursor / Codex / OpenCode / OMP / Alma | 会话执行、原生自动记忆、仓库级规则加载 | 跨端 canonical 生命周期治理与外部基准分拣 |

</details>

---

## 文档导航与验证

| 文档 | 说明 |
|---|---|
| [docs/NORTH_STAR.md](docs/NORTH_STAR.md) | `v0.7` 产品愿景、外部方法论对撞主线、能力分层与架构边界 |
| [docs/ROADMAP.md](docs/ROADMAP.md) | `v0.7` P0/P1/P2 已发布里程碑、冻结轨道与已实证放弃方向 |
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
