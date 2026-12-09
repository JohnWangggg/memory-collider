# Memory Collider

[![CI](https://github.com/JohnWangggg/memory-collider/actions/workflows/ci.yml/badge.svg)](https://github.com/JohnWangggg/memory-collider/actions/workflows/ci.yml)
[![release](https://img.shields.io/github/v/release/JohnWangggg/memory-collider)](https://github.com/JohnWangggg/memory-collider/releases)
[![license](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

[English README](README.en.md) · [北极星愿景](docs/NORTH_STAR.md) · [偏航复盘](docs/DRIFT_AUDIT.md) · [路线图](docs/ROADMAP.md) · [参考手册](docs/reference.zh.md) · [变更日志](CHANGELOG.md)

打破个人 AI 记忆的「局部最优陷阱」：把你的知识图谱、真实工作流习惯与外部高阶方法论做有证据的认知对撞，让跨项目心法与上游新护栏**可审、可验证、可回滚**地沉淀到本地 skill 上。

## 定位

Memory Collider 不是又一个静态 skill 安装器、实时 Hook 规则器，也不替代 Nowledge Mem 之类的个人记忆数据库。它架在个人知识图谱记忆层与外部高阶工程方法论之间，做两件纯个人记忆做不到的事（详见 [北极星愿景](docs/NORTH_STAR.md) 与 [v0.6 路线图](docs/ROADMAP.md)）：

- **v0.1–v0.5（已交付底座）**：**local-first 的 skill 生命周期与踩坑护栏引擎**——订阅多源上游，把 canonical 副本编译到多个 agent 目标端，再把「上游变化 + 本地手写改动 + 真实会话摩擦 + 规则审计证据」四方碰撞成可审、可验证、可回滚的小补丁。
- **v0.6（当前主线）**：**图谱跨项目提纯 + 外部标尺认知对撞 + Subgraph OKF 交换**——直接消费 Nowledge Mem 的 Communities / Crystals / Bridges 提炼跨项目方法论，对「没报错但低效的常规习惯」输出有证据的 Workflow Retro，并打通领域子图 OKF ↔ Harness Adapter 互换。

| 相邻工具 | 它主要回答 | Memory Collider 的边界 |
|---|---|---|
| `vercel-labs/skills` / skill installers | 「怎么发现、安装、分发 skill？」 | Memory Collider 从安装之后开始：同步、维护、审计、修复、回滚 |
| `backpass` | 「怎样从会话证据改进 AGENTS.md / skills？」 | 核心证据理念相邻；Memory Collider 额外覆盖上游订阅与基线、多端编译、事务回滚、规则审计、patrol 与团队分发 |
| `skilldrift` / drift scanners | 「上游 skill 变了吗？」 | Memory Collider 不只提醒 drift，还把 drift 与真实摩擦一起变成 gated patch |
| hook guardrails | 「如何在动作发生前拦截？」 | Memory Collider 不替代实时 hook；它维护那些规则/知识的长期生命周期 |

## 能力一览

- **四种上游**：`git`（浅克隆 + 稀疏检出）、`local_dir`、`raw_url`（ETag）、`okf` 知识包；同步时对隐藏 Unicode、管道执行、密钥外泄、提示注入直接阻断。
- **六源轨迹**：Nowledge Mem、Claude Code、opencode、Cursor、Devin CLI、omp 的本地会话，按 Session UUID 去重合并；opencode/devin/omp 的工具失败是结构化事实，不是从散文里推断。
- **结构化补丁**：模型只许输出 `patch_ops` 白名单原语，从不生成行号 diff；gatekeeper 校验引用必须逐字出现在所引线程里，幻觉证据直接丢弃。
- **事务写入**：canonical 与全部目标端共用一个 `history/<stamp>/manifest.json`，原子写 + 双重乐观锁，`collider rollback <stamp>` 一次撤干净。
- **规则审计闭环**：`collider audit` 裁决每条规则 `compliant / violated / unobserved`，`violated` 证据自动喂回碰撞管道触发重写提案，长期 `unobserved` 成为 `rule_bloat_prune` 的合法证据。
- **patrol 自动化**：`sync → collide → 轮换 audit` 定时执行，只在有已校验碰撞或复发时打扰你；同步失败降级用旧快照碰撞而不是整周缺席。
- **隐私 fail-closed**：`privacy_spaces` 锁死本地、新项目首检、L1/L2 脱敏、配置里永不存明文密钥。
- **团队协作**：`collider contribute` 把已复核碰撞变成上游 PR（证据永不出境），`collider team pull` 让组织钉住上游清单。

## 安装

```bash
go install github.com/johnwangggg/memory-collider/cmd/collider@latest
```

也可以从 [GitHub Releases](https://github.com/JohnWangggg/memory-collider/releases) 下载对应平台的预编译二进制（macOS / Linux / Windows，amd64 / arm64）。

## 10 分钟验证

无需 API key、无需真实会话、不写宿主目录；mock golden eval 验证碰撞管线的五条红线：

```bash
go build -o bin/collider ./cmd/collider
./bin/collider eval
./bin/collider eval --bloat
```

## 快速开始

```bash
collider init        # 建 ~/.memory-collider/（0700），不写任何宿主目录
collider doctor      # 校验配置与网关；任何 FAIL 退出码 2
```

在 `~/.memory-collider/config.yaml` 里加一个上游订阅：

```yaml
upstreams:
  - name: anthropic-skills
    type: git                 # git | local_dir | raw_url | okf
    url: git@github.com:org/skills.git
    ref: main
    paths: ["skills/"]
```

然后：

```bash
collider sync                      # 拉取上游快照，锁进 lockfile.json
collider collide --days 7          # 读真实会话，产出碰撞报告（先 Stage 1 摩擦簇，确认后再 Stage 2）
collider apply latest              # 人审 TUI 复核 → 写 canonical/ 并编译到目标端
collider apply latest --gui        # 同一复核纪律，原生桌面窗口
collider status                    # 上游锁版本、目标同步状态、skill 健康度
collider rollback <stamp>          # 不满意就整个事务撤掉
```

每条命令的完整语义、全部 flag 与退出码契约见 [参考手册](docs/reference.zh.md)。

## 命令一览

| 命令 | 干什么 |
|---|---|
| `init` / `doctor` | 初始化状态目录；诊断配置、网关与本地源 |
| `sync` | 同步上游快照与基线，安全扫描不通过即阻断 |
| `collide` | 四方碰撞：轨迹筛选 → 摩擦簇 → 碰撞 → gatekeeper 校验 |
| `apply` / `adopt` | 复核并落补丁；收编已有 skill 进托管 |
| `audit` | 裁决已有规则有没有用（只读技能，只追加账本） |
| `outcome` | 已应用护栏的复发追踪 |
| `eval` | 50 例 Golden 集复核管线红线（`--live` 验证真实网关） |
| `ignore` | 复核结论生效：跳过冷却 / 永久忽略 / 上游变更再提醒 |
| `history` / `rollback` | 应用记录回看；按 stamp 或技能回滚 |
| `patrol` / `schedule` | 无人值守巡逻；挂上 launchd / cron / 计划任务 |
| `ui` | 原生桌面窗口：只读证据总览、巡逻成本/价值信号面板、试用漏斗与规则钻取、裁决时间线，外观偏好只写 `state/ui_prefs.json` |
| `mcp` | stdio MCP 服务：默认只读 patrol / trial / verdict / signal summary；promote、rollback 必须有人在终端输入 yes |
| `export` | 导出为 rulesync 源目录，分发到长尾格式 |
| `mem` | Nowledge Mem MCP 通道（probe / push） |
| `trigger` | 薄触发 SKILL.md：会话结束拉起一次确定性碰撞 |
| `contribute` / `team` | 把碰撞变成上游 PR；组织级上游清单强制一致 |
| `projects` | 新项目首检（local / remote 隐私判定） |

## 四端编译契约

| 目标端 | 写入位置 | 规则 |
|---|---|---|
| `claude_code` / `agents_standard` | `<path>/<name>/SKILL.md` + `references/` | 校验 kebab-case ≤64、`description` ≤1024；外部软链接默认跳过，绝不写别人的包缓存 |
| `agents_md` / `CLAUDE.md` | `<path>` | 只改 `<!-- memory-collider:begin id="..." hash="..." -->` 围栏内；默认 `guardrails_summary` ≤300 tokens，超预算按行截断并注明全量在 `canonical/` |
| `cursor` | `<path>/<name>.mdc` | 强制 `description` / `globs` / `alwaysApply: false` / `managed_by: memory-collider`；无该标记的文件不动 |
| `nowledge_mem_mcp` | `http://127.0.0.1:14242/mcp` | 已绑 `skill_id` → `propose_skill_improvement` + `suggest_skill_check`；新 skill → `create_skill`。全部交 Mem 审批 |

围栏外的手写内容永远原样保留；同一个围栏重复编译是幂等的（内容相同即 `skip`）。

## 设计原则

完整的 invariant 清单在 [参考手册](docs/reference.zh.md#关键不变量)，这里是最能说明项目性格的几条：

- 配置里永远不存明文密钥：远端网关 `api_key` 必须是 `${ENV_VAR}`，只在内存展开。
- `<!-- memory-collider:preserve -->` 与 `## Local Overrides` 是禁区：补丁命中保护区一律拒绝，保护区只增不改。
- 预算是硬闸：`max_tokens_per_run` / `max_remote_cost_usd` 在发请求前算账，超了就中止；启用美元成本帽的 remote gateway 必须有 `pricing_per_1m`，否则调用 fail-closed，`max_remote_cost_usd: 0` 是明确的 token-only 模式。
- 同一规则重复提案会被拒绝，重复运行不会把 skill 越写越胖。
- 运行期日志不含对话原文与请求体；唯一例外是显式 `--debug-unsafe`，且先打印警告。
- `--json` 是契约不是开关：stdout 恰好一个 JSON 文档，空结果也是 `[]` 而不是一句话。
- 读不出来的文件是拒绝，不是覆盖；`EACCES` 永远不能当成「文件不存在」。
- `--dry-run` 是同一份计划的预览：走同一条路径，只是不落盘；未定价 remote 的美元估算显示 `unknown`，不伪装成 `$0`。

## 仓库布局

| 目录 | 内容 |
|---|---|
| `AGENTS.md` | 编码代理执行护栏、禁止事项与验证门禁 |
| `cmd/`, `internal/` | Go CLI 全部实现 |
| `phase0/` | Python 最小评估管线与 50 例 Golden 集（Go 管线必须与其逐条一致，测试钉住） |
| `docs/NORTH_STAR.md` / `DRIFT_AUDIT.md` / `ROADMAP.md` | 北极星定位、v0.5 偏航审计与 v0.6 路线图 |
| `docs/experiments/` | 真实外部包与工作流实验记录 |
| `docs/reference.zh.md` / `docs/reference.en.md` | 命令、编译契约与不变量的完整参考 |
| `internal/collide/prompts/` | Stage 1/2 提示词（与 `phase0/prompts/` 逐字节相同） |

## 验证

```bash
go test ./...                                         # Go 全量
python3 -m unittest discover -s phase0 -p "test_*.py" # Phase 0 Python
python3 phase0/eval_runner.py --mode mock             # 50 例 Golden（Python 侧，离线）
collider eval                                         # Go 管线跑同一套 50 例（mock，0.01s）
collider patrol --no-sync --dry-run                   # 巡逻的一次干跑（不发请求、不通知）
bash scripts/e2e_gui_apply.sh                          # 原生 apply GUI 端到端（本机桌面会话）
```

CI 在 macOS / Ubuntu / Windows 跑完整测试套件（含 race、govulncheck、JSON contract），并对四个平台交叉编译。Windows 不再只是交叉编译目标：路径、权限与换行差异都有回归覆盖。

## 贡献与安全

- 贡献流程见 [CONTRIBUTING.md](CONTRIBUTING.md)；安全问题见 [SECURITY.md](SECURITY.md)。
- 与 [magpie](https://usemagpie.ai) library 协同分发的可选集成见 [参考手册](docs/reference.zh.md#与-magpie-library-协同可选)。

## 许可证

MIT，见 `LICENSE`。
