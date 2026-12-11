<div align="center">

<img src="docs/assets/logo.svg" alt="Memory Collider" width="112" height="112" />

<h1>Memory Collider</h1>

<p><strong>不做第二套记忆系统。</strong><br/>
从你授权的真实工作材料里，找出下一次同类任务最值得改的一步——附逐字证据、先「只试这次」（零持久写入），用实测少返工决定要不要留下。</p>

<p>
  <a href="https://github.com/JohnWangggg/memory-collider/actions/workflows/ci.yml"><img src="https://github.com/JohnWangggg/memory-collider/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://github.com/JohnWangggg/memory-collider/releases"><img src="https://img.shields.io/github/v/release/JohnWangggg/memory-collider" alt="Release" /></a>
  <img src="https://img.shields.io/badge/go-1.24%2B-00ADD8?logo=go&logoColor=white" alt="Go 1.24+" />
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

个人 AI 记忆与宿主原生规则（如 Nowledge Mem 的后台规则/技能草稿、Claude Code auto-memory、Cursor Rules、Codex `AGENTS.md`）已经越来越擅长记录历史与整理偏好。真正卡住日常提效的，往往不是“AI 记不住”，而是三件事：

| 维度 | 宿主原生自动记忆 | 普通 AI 复盘 | **Memory Collider** |
|---|---|---|---|
| **打破回音室陷阱** | 持续强化“没报错但低效”的旧习惯 | 建议泛泛、容易自圆其说 | 将真实中段返工与版本化外部基准（`rework-v1`）硬对撞 |
| **证据可靠性** | 摘要文本，难溯源 | 引语不校验，易幻觉拼接 | **单字段逐字引语门禁** + 独立事件去重防双重计数 |
| **冷启动门槛** | 绑定单一宿主 | 手动复制，无隐私护栏 | **默认零 Mem、零配置**（`--input`、`--stdin`、`--current-project --source opencode`） |
| **写入克制** | 静默往规则文件追加 | 手动粘贴维护 | **先「只试这次」（0 持久写入）**，实测有效后再事务编译与一键回滚 |
| **隐私与安全** | 依赖宿主策略 | 人工手动打码 | **Fail-closed 隐私门禁**、L1/L2 脱敏、单步模式强制仅限本地 loopback |

Memory Collider 坚持克制且可证伪的闭环：**零 Mem 冷启动的证据门禁单步复盘（`collider retro`）→ 一次只试一步（0 持久写入）→ 证实少返工后再事务编译到目标端并支持一键回滚**。Nowledge Mem 知识图谱作为**可选进阶层**保留，不再作为首跑前提（详见 [设计愿景](docs/NORTH_STAR.md) 与 [路线图](docs/ROADMAP.md)）。

---

## 工作原理

```mermaid
flowchart LR
    subgraph Input["授权的本地工作材料（显式、最小权限）"]
        I["--input <file> · --stdin\n（导出对话、修改前后稿、评审意见）"]
        O["--current-project --source opencode\n（当前目录精确匹配 · 只读 SQLite · 零 WAL sidecar）"]
    end

    subgraph Core["Memory Collider 核心（默认 Zero-Mem 单步模式）"]
        R["collider retro（默认单步）\n中段返工提取 · L1/L2 脱敏\n单字段逐字引语 & 独立事件门禁 · rework-v1"]
        Card["最多 1 张单步试用卡\n（改哪一步 / 理由与逐字引语 / 怎么验证有效）\n或诚实沉默（insufficient_evidence / blocked_by_privacy / no_worthwhile_change）"]
    end

    subgraph Optional["可选进阶层（--full / 多宿主持久化）"]
        G["Nowledge Mem 图谱 & 外部标尺包（role: benchmark）\ncollider retro --full · collider synthesize · collider apply / rollback"]
    end

    I & O --> R --> Card
    Card -. "仅在实测减少返工后" .-> Optional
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

### 60 秒跑通 Zero-Mem 单步复盘

无需 `config.yaml`、无需 Nowledge Mem、零网络请求、**0 持久写入**：

```bash
# 1. 对本地返工记录或导出的对话做零网络范围与 L1/L2 脱敏预览
collider retro --input ./notes/pr-rework.txt

# 2. 或直接从 stdin 管道传入（纯 UTF-8 文本或 retro-input/v1 JSON）
cat ./notes/pr-rework.txt | collider retro --stdin --json

# 3. 或只读拉取当前工作目录精确匹配的 OpenCode 会话（不生成 SQLite WAL sidecar）
collider retro --current-project --source opencode --json

# 4. 指定本地 loopback 网关，生成最多 1 张经过逐字引语校验的单步试用卡
collider retro --input ./notes/pr-rework.txt --gateway local-ollama
```

> 裸跑 `collider retro` 绝不扫盘、不读 stdin、不联网，直接返回显式的 `insufficient_evidence` 预览。

<details>
<summary><strong>可选进阶模式（<code>--full</code>、Nowledge Mem 图谱与多宿主持久化）</strong></summary>

```bash
# 初始化 ~/.memory-collider（0700）并做环境自检
collider init
collider doctor

# 拉取已订阅的 role:benchmark 上游包并自动执行静态安全扫描
collider sync

# 跑完整 v0.6 多段认知差分与四象限上游分诊
collider retro --full --upstream superpowers --space default --days 7 --out retro.md

# 从 Nowledge Mem 图谱跨项目提炼可复用原则（>=2 个独立项目）
collider synthesize --space default --min-projects 2 --out synthesis.md

# 审查后统一事务落盘；任何时候都可以一键回滚
collider apply latest
collider rollback <stamp>
```

</details>

全部命令、配置字段与四端目标规格见 [Go CLI 详细参考](docs/reference.zh.md#go-cli-详细参考)。

### 真实输出长什么样？

默认单步模式下，未配置网关时 `collider retro` 仅预览精确输入范围，不调用模型、不生成建议（**0** 持久写入）；指定本地网关后，只输出**一条带逐字引语证据的可验证动作**或诚实沉默态（`insufficient_evidence` / `blocked_by_privacy` / `no_worthwhile_change`）。完整 `--full` 分诊与 `synthesize` 脱敏样例见 [docs/examples/sample-outputs.md](docs/examples/sample-outputs.md)。

```markdown
# Single-Step Retro

- Rubric: `rework-v1`
## Step To Try Once

Confirm required fields, owner, and deadline before drafting section 2.

- **Why:** Section 2 had to be redone because owner and deadline were not confirmed before drafting.
- **How to verify:** Zero post-draft revisions for missing owner or deadline fields.
- **Rubric anchor (`rework-v1`):** "Confirm scope, acceptance criteria, and key fields before drafting or coding."
- **Scope note:** backed by a single evidence source — suitable for a one-time trial, not a cross-session habit.
- **Verbatim evidence:**
  - `thread:input-session-1` — "Wait, we forgot owner and deadline, please redo section 2."
```

---

## 核心能力

### 1. 默认 Zero-Mem 单步复盘（`collider retro`）
- **显式最小权限输入**：支持 `--input <file>`、`--stdin`（纯 UTF-8 或 `retro-input/v1` JSON）以及 `--current-project --source opencode`。
- **中段返工提取**：保留会话中间真正发生返工、回滚与报错的片段，不再只截取首尾消息。
- **单字段逐字引语门禁 & 独立事件去重**：每条引语必须在单个字段内逐字命中（禁止跨字段拼接），且重复导入或线程+衍生 Crystal 不会冒充多条独立证据。
- **一卡或诚实沉默**：最多给出一条具体动作（改哪一步 / 理由 / 如何判定有效），证据不足则诚实沉默。

### 2. 完整认知差分与四象限上游分诊（`collider retro --full`）
- **绝不批量灌装外部包**：以 `role: benchmark` 接入只读参考池，按 `already_internalized` / `high_value_gap_pilot` / `heavy_needs_adaptation` / `not_applicable` 四象限分诊，只把证实有认知增益的极少数推进 `pilot → active`。
- **结构化升级建议**：反复靠散文提醒仍会违背的规则，直接建议升级成 `lint`、`test` 或校验脚本，而不是继续堆提示词。

### 3. 可选图谱提纯、Subgraph OKF 与事务多端编译
- **跨项目提纯（`collider synthesize`）**：直接消费 Nowledge Mem 的 `communities`、`crystals` 与 `bridges`，仅将跨越 ≥2 个独立项目的同构原则提炼为全局 skill，并隔离单项目私有细节。
- **子图知识包交换（`collider subgraph`）**：导出脱敏 OKF 知识包，先静态扫描再与本地图谱和 canonical skill 做差分。
- **四端事务编译与一键回滚（`apply` / `rollback`）**：详见 [四端编译契约](docs/reference.zh.md#四端编译契约)，`canonical/` 与全部目标端（`.claude/skills`、`.agents/skills`、`.cursor/rules`、`AGENTS.md`）共享同一个 `history/<stamp>/manifest.json` 原子回滚，并保留 `disable-model-invocation: true` 手动触发语义。

---

## 生态定位与边界

| 层级 | 负责方 | 核心职责 | 不做什么 |
|---|---|---|---|
| **记忆与知识图谱** | Nowledge Mem（可选） | 会话采集、实体/关系图谱、社区聚类、晶体沉淀 | 外部方法论对撞、多端编译与事务回滚 |
| **证据门禁复盘与编译** | **Memory Collider** | 零 Mem 单步复盘、逐字证据门禁、可选图谱提纯与四象限分诊、事务多端编译 | 原始记忆存储、实时拦截工具调用 |
| **执行运行时** | Claude Code / Cursor / Codex / OpenCode / OMP / Alma | 会话执行、上下文加载、运行时 Hook | 跨端规则生命周期治理与外部基准分诊 |

---

## 默认安全与工程底线

Memory Collider 默认 **local-first、fail-closed**，完整列表见 [关键不变量](docs/reference.zh.md#关键不变量)：

- **隐私硬门禁**：单步模式一律拒绝远端/非 loopback 网关（`blocked_by_privacy`，退出码 `2`，零请求），并对 loopback 客户端禁代理、禁重定向、拨号校验 loopback IP；完整模式默认拒读 `privacy_spaces` 与未知项目，任何 LLM 请求前强制执行 L1/L2 脱敏。
- **最小权限只读访问**：`--current-project --source opencode` 原样解析 canonical 目录并精确匹配（排除子目录、兄弟前缀与空格裁切），遇到活跃 WAL 数据库时直接拒绝而非偷偷创建 `-wal`/`-shm` sidecar。
- **上游安全扫描**：任何外部仓库或 OKF 包在被模型读取前，先由静态扫描器拦截隐藏 Unicode、管道执行、密钥外泄、提示注入与未审提权。
- **防幻觉与防膨胀**：机器补丁仅允许白名单 `patch_ops` 原语；`<!-- memory-collider:preserve -->` 与 `## Local Overrides` 保护区只增不改。
- **原子事务与预算硬闸**：双层乐观锁 + 单 `manifest.json` 原子回滚；`max_tokens_per_run` 与美元成本帽在发请求前核算，超限即中止。
- **严格契约**：`--json` 保证 stdout 仅输出单个 JSON 文档，阻断/拒绝态统一返回退出码 `2`。

---

## 文档导航与验证

| 文档 | 说明 |
|---|---|
| [docs/NORTH_STAR.md](docs/NORTH_STAR.md) | `v0.7` 产品愿景、返工减负第一原则与架构边界 |
| [docs/ROADMAP.md](docs/ROADMAP.md) | `v0.7` P0/P1/P2 门禁、冻结轨道与工作队列 |
| [docs/examples/sample-outputs.md](docs/examples/sample-outputs.md) | 脱敏后的 `retro` 与 `synthesize` 真实输出样例 |
| [docs/reference.zh.md](docs/reference.zh.md) · [docs/reference.en.md](docs/reference.en.md) | CLI 完整参考、四端编译契约与关键不变量 |
| [AGENTS.md](AGENTS.md) | 编码代理执行护栏与验证门禁 |
| [CONTRIBUTING.md](CONTRIBUTING.md) · [SECURITY.md](SECURITY.md) | 贡献指南与安全披露流程 |

本地完整验证：

```bash
make check                      # gofmt, go vet, go test, phase0 unittest, -race, collider eval
make cross                      # linux/darwin/windows 交叉编译
./scripts/check_public_hygiene.sh
```

## License

基于 [MIT License](LICENSE) 开源。
