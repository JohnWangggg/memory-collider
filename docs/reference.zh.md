# Memory Collider 参考手册

命令、编译契约与不变量的完整细节。阅读顺序：先读 [README](../README.zh.md) 的快速开始，需要精确语义时回到这里。

## 目录

- [CLI 详细参考](#go-cli-详细参考)
- [四端编译契约](#四端编译契约)
- [关键不变量](#关键不变量)
- [与 magpie library 协同](#与-magpie-library-协同可选)

## Go CLI 详细参考

```bash
go build -o bin/collider ./cmd/collider          # 或 go run ./cmd/collider ...
export MEMORY_COLLIDER_HOME=~/.memory-collider # 默认即此
export MEMORY_COLLIDER_REMOTE_KEY=...     # config 里只存 ${ENV_VAR}，不存明文
```

1. `collider init` — 建 `~/.memory-collider/`（0700，文件 0600），写 `config.yaml` / `redaction.yaml` / `bindings.yaml`，并清点 `~/.claude/skills`（软链接只记录不跟随）。**不写任何宿主目录**：薄触发 `SKILL.md` 由 `collider trigger install` 显式安装。
2. `collider doctor` — 校验配置与网关：本地网关做真实 TCP 探测，远端只检查 `${VAR}` 是否已设置；`nowledge_mem` 对 MCP 端点做一次 `initialize`（不读正文、不花 token），端点不通但 `nmem` 在 PATH 上则降级为 warn；此外会真的**逐个解析**所有账本与状态文件（`outcomes` / `audit-verdicts` / `audit-violations` / `trial-ledger` / `watermarks` / `decision-ledger` / `project-registry` 及其复发记录）——它们是 `outcome`、`trial status`、`history` 这些命令真正读的东西，损坏时那些命令会失败（`outcome` 退出 2、`trial status` 退出 1），所以这里也是 `fail` 而不是 warn；健康时只打印一行 `state  every ledger and store parses`。这张表由测试守门：`TestDoctorCoversEveryHomeLoader` 遍历 `cli` 之外的每个包，枚举所有 `func X(home string) (T, error)` 形状的加载器，没有登记就构建失败——「文件长了读者、诊断没跟上」这类洞从此是编译期问题而不是习惯问题。团队清单也区分了缺失（warn）与损坏（fail）。还会**加载**两个运行期依赖的文件——`redaction.yaml`（自定义正则编不过就 fail：字典坏了不是「少脱敏一点」的理由，所有要脱敏的命令都会停）与 `bindings.yaml`（坏掉会挡住 `adopt` 记账）；还会检查**每个托管技能真正的落点**（`<目标目录>/<name>`），而不只是目标目录本身——目录可能是个普通目录，而里面那个技能是指向别人包缓存的符号链接，正是 `compile.Plan` 会 `skip` 的情形；再逐个读 `canonical/` 与 `cache/bases/` 下的 SKILL.md，把加载器会静默丢弃的技能（解析失败、`name`/`description`/`compatibility` 越界）点名报成 warn。任何 `FAIL` 退出码 2。`--json` 输出一份文档：`{home, checks:[{name,status,detail}], summary:{ok,warn,fail}}`；检查失败时文档照常输出、退出码仍是 2。
3. 在 `config.yaml` 里加订阅：

```yaml
upstreams:
  - name: anthropic-skills
    type: git                 # git | local_dir | raw_url | okf
    url: git@github.com:org/skills.git
    ref: main
    paths: ["skills/"]        # sparse-checkout；写法会被规范化（"skills/"、"./skills" 等价）
    tags: [ai-skill]          # 可选：只同步 frontmatter 命中这些标签的 skill（笔记库里混着散文时必用）

  - name: team-pack
    type: okf                             # Open Knowledge Format 知识包（v0.2）
    role: benchmark                       # 可选：active（默认）| benchmark（只供 retro/分诊，不编译到目标端、不参与被动 audit）| pilot | ignored
    path: ~/Notes/knowledge               # 包根目录，需有 index.md 或 okf.yaml
    paths: ["guardrails", "playbooks"]    # 可选；只扫这些子目录
```

> 说明：声明 `disable-model-invocation: true` 的手动触发 skill 在 `agents_md` / `cursor` 这类常驻目标端会被明确拒写（防止静默退化成常驻规则），仅在 skill-dir 目标端原样保留；在 `collide` / `audit` 中亦不会被误判为 `trigger_mismatch` 或被动 `unobserved` 剪枝。旧版单条记忆扁平抓取 `collider trial harvest` 已标为 legacy，跨项目规则提炼请优先使用 `collider synthesize`。

4. `collider sync` — 支持四种上游：`git`（浅克隆 + 稀疏检出）、`local_dir`、`raw_url`（带 ETag，304 零解析）、`okf`（Open Knowledge Format 知识包）。OKF 只把 `type: procedure|playbook|guardrail|rule` 且 `status` 不是 `draft|deprecated` 的笔记编成 skill，并**自动跟随一跳相对 Markdown 链接**把被引用的文件一并纳入（`[checklist](../references/checklist.md)` 会一起落进 `references/`）；越出包根的链接一律丢弃——包外的文件不属于这个包。快照进 `cache/bases/<upstream>/<skill>/`，锁进 `lockfile.json`（commit/etag）。发现隐藏 Unicode、管道执行、密钥外泄、提示注入即 **阻断**（退出码 2）。
5. `collider collide` — 轨迹六源：Nowledge Mem（MCP 优先，端点不可达降级 `nmem` CLI）+ 本机 Claude Code 会话日志（`local_sources.claude_code.logs_dir` 下 `--days` 内的 `.jsonl`）+ opencode 会话库（`local_sources.opencode.db_path`，只读打开）+ Cursor composer 库（`local_sources.cursor.db_path`，P2 内部格式，只取 bubble 类型/正文/工具状态）+ Devin CLI 会话库（`local_sources.devin.db_path`，树形存储：流式重写的节点取最新版本、从主链叶子回溯线性化、放弃的分支不进线程）+ omp 会话日志（`local_sources.omp.dir`，每个项目目录下一会话一 JSONL：事件按 parentId 成树、追加写入，从文件末尾的事件 id 回溯 parentId 链线性化，回退放弃的分支不进线程；`toolResult.isError` 是结构化事实，session 行直连 `cwd` 项目归属零推断）。多源同一会话按 Session UUID / opencode 的 `ses_<base62>` token（大小写无关）去重合并，合并时保留带结构化工具状态的副本。opencode 与 devin 是**不用猜**的工具报错来源（`state.status` / `tool_call_state` 结构化状态，失败是事实而不是从散文里推断）；devin 还是唯一项目归属零推断的本地源（`sessions.working_directory` 直连，`cursor` 的无归属哨兵问题不存在）。opencode 的报错精度实测：它的 `part` 行带 `state.status`，失败是事实而不是从散文里推断（实测同一条会话 200 条消息里精确标出 2 次报错、工具名 `bash 77 / edit 42 / write 16`）。opencode 自身的管道故障（`[Permission] … permission service is unreachable`、`[HookProxy] … HTTP 503`）不计入工具失败——Stage 1 提示词本就排除外部不可抗力，把它们算成摩擦只会买到注定返回空簇的调用。Stage 0 摩擦筛选（全量读线程，不只看开头）→ Stage 1 抽取摩擦簇 → Stage 2 与召回 skill 碰撞 → Stage 2.5 校验（类型白名单 / 引用可回溯 / 补丁可应用 / 保护区完好 / 预算）。产物写成 `reports/collide-<UTC>.json` 与其同名 `.md` 姊妹文件（同一份报告、同一时刻，人读 `.md`、机器读 `.json`——`collider apply` 只认 `.json`），同时追加 `state/decisions.jsonl`。已消费进度记进 `state/watermarks.json`（`(adapter, space, thread_id, last_message_index)`），`--days` 滑动窗口不会重复抽取同一批旧对话；`--all` 显式重读。

```bash
collider collide --days 7 --space default          # 轨迹来源：先走 Nowledge Mem MCP，端点不可达降级 nmem CLI
collider collide --session ~/.claude/projects/<p>/<id>.jsonl
collider collide --stage1-only                      # 只看摩擦簇
collider collide --dry-run                          # 只估算：待处理会话数 / Stage 1、2 Token 与费用，不发一个请求；remote 缺 pricing 时费用显示 unknown 而不是 $0
collider collide --inspect-redaction                # L4 出境前审计：打印 L1/L2 脱敏后真正会发出去的正文
collider collide --from-stage1 <checkpoint>         # 人工确认后跑 Stage 2（不重读轨迹源，只计 Stage 2 费用）
collider collide --all                              # 无视水位线重读
collider collide --debug-unsafe                     # 把请求体打到 stderr（唯一允许对话原文进日志的开关）
collider collide --trace-window 600                 # 每条线程只读最新 600 条（0 = 整条）；摩擦总在尾部，不是开头
collider collide --source opencode,cursor           # 只读这些源族（nowledge_mem / claude_code / opencode / cursor / devin / omp）；omp 与 cursor 一样身兼 Mem 来源标签与本地存储，`--source omp` 两者都读、按 UUID 去重
collider collide --project ~/code/go-crawler        # 只碰工作目录在这个项目内的线程；标题型 hint 不算，见下
```

`--project` 按线程的 `project_hint` 过滤：Claude Code 记的是会话 `cwd`，opencode 与 Nowledge Mem 记的是人写的标题。**只有绝对路径参与匹配**（`~` 会展开，`EvalSymlinks` 后按目录前缀比较，`repo-old` 不匹配 `repo`）；标题不是路径，所以永远不算——否则一句"修 crawler 的 bug"就会把无关会话算进这个项目。过滤在去重**之前**跑，一条都不剩时退出码 0 并给出 `N outside it, M with no path hint`：空结果要能区分"这个项目没踩坑"和"这些线程根本没记路径"。

启用 opencode 源（`local_sources.opencode.enabled: true`；`collider doctor` 的 `opencode` 行会报最近 7 天会话数）：

```yaml
local_sources:
  opencode:
    enabled: true
    db_path: ~/.local/share/opencode/opencode.db
  cursor:                                   # 可选；内部格式，解析失败只跳过不中断
    enabled: true
    db_path: ~/Library/Application Support/Cursor/User/globalStorage/state.vscdb
  devin:                                    # 可选；Devin CLI  sessions.db，结构化工具状态 + 工作目录归属
    enabled: true
    db_path: ~/.local/share/devin/cli/sessions.db
  omp:                                      # 可选；omp 会话日志目录，isError 结构化事实 + cwd 直连归属
    enabled: true
    dir: ~/.omp/agent/sessions
```

- `collider synthesize` — 消费 Nowledge Mem 图谱快照（`communities`、`crystals`、`bridges`），跨 ≥2 个独立项目/社区提炼同构工程方法论，并强制执行可移植性与作用域隔离闸门（拒绝单项目私有路径、Bundle ID、色值、专属 API 与项目名泄露进全局 skill；单项目规则自动路由至 `project:<id>`）。经人工复核后可通过 `--adopt` 走统一事务落盘并支持 `collider rollback <stamp>` 回滚：

```bash
collider synthesize --space default --min-projects 2 --communities 20 --crystals 20 --bridges 10
collider synthesize --input snapshot.json --out synthesis.md --json
collider synthesize --input snapshot.json --adopt --select atomic-manifest-writes --dry-run
collider synthesize --input snapshot.json --adopt --yes --force
```

- `collider retro` — Mode B 外部高手包分拣与认知差分：
  - **主路径：外部高手包四桶分拣与完整认知差分（`--upstream <pack>` / `--benchmark <path>` / `--full`）**：直接传 `--upstream <pack>` 或 `--benchmark <path>` 即可运行 4 桶渐进式分拣与认知碰撞（无需再附带 `--full`），加 `--full` 可跨全部缓存上游包运行并组合 `--graph`、`--sessions`、`--emit-report`、`--out`、`--space`；所有外部基准文本在进入 LLM 前强制经由 `internal/upstream/scan.go` 静态安全扫描，只读外部包兼容社区 `SKILL.md` 嵌套 YAML `metadata`，并启用 Anti-Fluff 校验闸门（至少 ≥2 条独立本地图谱/会话引用 + 逐字引语与外部基准锚点，无真实差距时输出安静报告）。
  - **保留辅助模式：Zero-Mem 本地预览 / 单步辅助（裸跑 / `--input <file>` / `--stdin` / `--current-project --source opencode` / `--gateway <local-name>`）**：无需配置 `config.yaml` 或 Nowledge Mem，0 持久写入、仅输出 stdout（拒绝 `--out`）。裸跑直接返回 `insufficient_evidence`（不读 stdin、不探测来源、不联网）；显式传入 UTF-8 文本、`retro-input/v1` JSON 或 `--current-project --source opencode`（严格精确匹配当前工作目录且只读不生成 SQLite WAL sidecar）默认做零网络本地预览（不回显敏感原文、保留中段返工片段与 L1/L2 脱敏统计）；传入本地 loopback `--gateway` 时对照内置版本化短基准 `rework-v1` 输出最多 1 张经过逐字引语校验的单步试用卡或诚实沉默状态（`insufficient_evidence` / `blocked_by_privacy` / `no_worthwhile_change`），远端网关一律以 `blocked_by_privacy` 拒绝（退出码 `2`）。

```bash
collider retro --upstream superpowers --space default --out retro-superpowers.md
collider retro --upstream superpowers --graph snapshot.json --sessions sessions.json --emit-report upgrades.json --json
collider retro --full --space default --source claude-code,omp,cursor --days 7 --benchmark ./playbooks/tdd.md --out retro.md
collider retro --json
collider retro --input ./notes/pr-rework.txt --json
collider retro --current-project --source opencode --json
cat ./notes/pr-rework.txt | collider retro --stdin --gateway local-ollama --json
```

- `collider subgraph` — 子图 OKF 导出与同伴知识包差分：
  - `collider subgraph export`：按 `--community`、`--label`、`--entity` 或 `--space` 切片图谱快照，强制执行 L1/L2 脱敏、私有路径清洗与 fail-closed 公共卫生检查，输出自包含 OKF 包（`index.md`、`crystals/`、`procedures/`、`skills/`），加 `--include-skills` 可一并导出匹配切片的全局 canonical 技能（自动排除 `user-preferences`），加 `--adapters` 可同步编译多端适配器目录（`.claude/skills`、`.cursor/rules`、`AGENTS.md`）。
  - `collider subgraph diff`：先对外部同伴 OKF 包做静态安全扫描（`internal/upstream/scan.go`），再对照本地社区与 canonical skill 结构化区分缺失高价值流程、已覆盖实践与本地环境冲突：

```bash
collider subgraph export --space default --community storage --label reliability --entity atomic --graph snapshot.json --out ./bundle --include-skills --adapters --json
collider subgraph diff ./peer-bundle --space default --graph snapshot.json --semantic --out diff.md --json
```

6. `collider apply [report]` — 写 `canonical/` 并**编译到四个目标端**。写入前重新哈希目标文件：报告生成后有人改过就拒写（退出码 2）。每个被覆盖的文件都先备份，**canonical 与四个目标共用同一个 `history/<stamp>/manifest.json`**——两个 stamp 意味着 `collider rollback` 只能还原一半，而留下的那一半正好是带补丁的。报告为空、甚至还没有报告，而 `canonical/` 领先于目标端时，`apply` 会把这份待编译收尾并返回 0：`collider status` 里那句 `N file(s) to compile; run `collider apply`` 指的就是它，而在此之前照做只会得到 `no reports yet`。带 `--filter` / `--only` / `--id` 时不这么做——显式选择某一批碰撞，不该顺带编译整棵树。
   交互复核默认是 bubbletea TUI：终端宽度 ≥96 列时自动切**双栏**（左列表、右详情与彩色 diff），列表行用 `· / + / - / ~` 单字符表示 pending/accept/skip/ignore，保证一行一条不换行错位；窄终端退回单栏。`--gui` 改用原生桌面窗口复核：同一个预渲染 `Item`、同一批 accept / skip / ignore / mem / hand-edit 语义，GUI 只展示并回传 Decision；账本、备份与编译仍全部归 `apply` 调用方。

```bash
collider adopt <path>              # 收编一个已有 skill（SKILL.md 及其 references/ 一起进 canonical/）
collider apply latest              # 最新报告
collider apply reports/x.json --only systematic-debugging --dry-run
collider apply latest --yes --filter severity=high        # 只接受高危碰撞（CI 里用）
collider apply latest --yes --min-severity medium --filter type=missing_guardrail
collider apply latest --gui                              # 原生窗口复核；退出时未决项仍记 pending，不写成 skip
```

`--filter` 的键是闭集 `severity / type / skill / project`，可重复：同名键之间是"或"，不同键之间是"且"；`--min-severity` 是阈值并与 `--filter severity=` 取交集（两个都写就是两个约束都要满足）。键名写错、值写空、severity 或 collision type 拼错一律报错而不是忽略——静默放行会让 `--filter serveity=high` 变成"接受全部"。过滤器（或 `--only`）一个都没选中时退出码 2 并回报写下的条件：脚本里"什么都没匹配"和"运行成功但无改动"必须可区分。

7. `collider adopt <path>` — 把手工维护的 skill 或外部软链接正式纳入托管：校验 frontmatter → 复制进 `canonical/global/`（或 `--scope project:<id>` 时的 `canonical/projects/<id>/`）→ 在 `bindings.yaml` 记录来源 → 编译到**该作用域**的目标端。`--mem-skill-id` 可顺手绑定 Nowledge Mem skill。

```bash
collider adopt ~/.claude/skills/my-debug --dry-run
collider adopt ./team-skills/release-check --mem-skill-id skill_abc123
collider adopt ./crawler/rules/repo-conventions --scope project:crawler
```

作用域决定写到哪里，而不是"尽量都写"。配置里 `scopes.projects[].root` 是仓库根，项目目标的 `path` 约定为相对路径（`./AGENTS.md`、`./.cursor/rules`），**相对 root 解析而不是相对当前工作目录**——否则同一条命令在别的目录里跑就会把规则写进那个目录。全局 skill 只写全局目标，项目 skill 只写自己项目的目标：跨作用域提升是设计契约明令禁止的（来自 `privacy_spaces` 的结论未脱敏不得升 global），所以编译按 `(skill, scope)` 配对，不是全部目标做笛卡尔积。`--scope` 的 id 会被当成 `canonical/projects/` 下的目录名，因此 `id` 里出现 `/`、`\`、`.`、`..` 在 `collider doctor`/加载时就报错。


8. `collider status` — 上游锁版本、各作用域目标（`Targets (N)` 每行带 `global` / `project:<id>`）、`bindings.yaml` 行数、以及每个托管 skill 的健康度：它属于哪个作用域、与**该作用域**的目标端是否同步（差几个文件）、Token 是否超 2500 预算。`Review ignores: N in force, M cooling down` 是复核账本的现状：一直在生效的忽略说明这条碰撞反复被判定为噪音，冷却中的会自己回来。账本读不出来时报 `unreadable` 而不是显示 0——把解析失败画成"没有忽略"会让人以为护栏是开着的。

9. `collider mem probe` / `collider mem push [report]` — Nowledge Mem MCP 通道：`probe` 只做 `initialize`；`push` 把报告里的 `propose_skill_improvement` / `suggest_skill_check` 送进 Mem。**目标 skill_id 只取自 `bindings.yaml`，模型在报告里写的 id 一律不采信**；未绑定就跳过并告警。Mem 审批与 A/B 自行跑，本地不静默激活。

10. `collider trigger status` / `collider trigger install [--dir] [--force]` — 薄触发 `SKILL.md`：只干一件事，`collider collide --session <本次会话>` 拉起一次确定性碰撞，然后把评审交回终端（宿主 Agent 评审自己产出的提案即"球员兼裁判"，因此触发 skill 明令禁止它执行 `collider apply` / `collider adopt` / `collider rollback`）。`init` 不会替你装，`trigger status` 区分 `missing / current / stale`。 默认**不覆盖**被手改过或旧版本写入的文件：`trigger status` 报 `stale` 时，`install` 会拒绝并提示 `--force`（覆盖会丢掉文件里属于人的那几行——本工具其他写入路径都保留手改）。

11. `collider outcome` — 已应用护栏到底有没有用。`collider apply` 把每条改动写进 `state/outcomes.jsonl`；之后每次 `collider collide` 若在**比补丁更新**的线程里再次验证出同一 `(skill, collision_type)`，就记一次复发（写进 `state/recurrences.jsonl`，同时出现在报告 `recurrences` 里）。判据只用 gatekeeper 已接受的碰撞，模型幻觉出来的摩擦不能把好护栏判成坏的；补丁来源线程本身不算复发。

```bash
collider outcome            # 每条护栏：应用次数 / 最近应用 / 复发次数与最近复发时间
collider outcome --json
```

12. `collider eval` — 用本二进制重跑 phase0 的 50 例 Golden 集，复核五条准出红线。不加 `--live` 时每个用例用它自带的 `mock_stage1/mock_stage2` 作答，量的是管线而不是模型；`--live` 换成交付配置里的网关作答，用来验证"换了本地/远程模型还守不守得住"；live 全程要十几分钟，因此在终端里逐例往 stderr 打 `[i/N] <case_id>`（`--json` 或重定向时不打，避免污染机器可读输出）。用例集已编进二进制（`internal/golden/data/`），`--cases` 可审计更新的集合或跑第六类碰撞的 3 例。**Go 管线必须与 phase0 逐条一致**：测试 `TestEmbeddedSetMatchesPhase0` 在副本与 `phase0/evals/` 漂移时直接失败。

`--fixed-stage1` 把每个 case 自带的 stage 1 extraction 固定为重放值、只让后续 stage 走 live 网关；做 stage 2 prompt ablation 时它能消除 extractor 方差，并确保 negative case 的干扰簇真正进入 stage 2。JSON 报告中每个 case 都有 `run_results`，逐样本保留 accepted/rejected 计数、详情、recall、usage 与是否通过；case 级与逐样本同时记录原始 stage 2 可观测性：`proposals` 统计 stage 2 在 gatekeeper 之前返回的全部 collision，`destructive_proposals` 统计其中补丁会移除既有规则文本的提案（`delete_block`，或替换后字节变短的 `replace_block`——与 gatekeeper 同一谓词），`proposal_details` 以 `skill / collision_type (confidence)` 标注并加 `[destructive]` 标记。低置信度的破坏性提案只会被拒为 `below_confidence_threshold`（gate 只在没有更早 reason 时才评估破坏性佐证），这些计数是报告中唯一能看到原始破坏性的地方。`rejected_details` 标签同样携带 collision type 与 confidence：`skill / collision_type (confidence): reasons`。`--repeat <n>` 下 case 级 `accepted` / `rejected` / detail 标签聚合所有样本，groundedness 与 patch applicability 也按所有样本计算，不再只看最后一轮。`--max-skill-tokens <n>` 可临时压低 eval 门禁与 stage 2 payload 中的每技能 token 预算（0 表示管线默认值），用于压测结构化预算输入与门禁行为。`--stage1-prompt <file>` / `--stage2-prompt <file>` 是 live prompt ablation 入口：它们只替换本次运行的系统提示词，不改写嵌入提示词或技能文件。因为 mock 回复不读取 system prompt，两个 flag 不带 `--live` 会直接以退出码 2 拒绝，避免产生“看起来跑了其实什么都没测”的假证据。空文件是合法对照组，表示无系统提示词；`--json` 报告中的 `prompt_overrides` 会记录每个覆盖提示词的 SHA-256 与字节数，不记录本地路径。live eval 与 `collide` 共用同一份 run-wide 预算：stage 1 和 stage 2 合计受 `max_tokens_per_run` / `max_remote_cost_usd` 约束；`--json` 报告记录本次生效的 `max_skill_tokens`，并在顶层和每个 case 的 `usage` 中记录 calls、输入/输出 tokens、成本、retries/repairs 与 `cost_known`，使 ablation arm 既能比质量也能比实际消耗。

```bash
collider eval                       # mock：0.01s，五条红线全绿
collider eval --live                                         # 文本报告；终端里逐例打 [i/N] 到 stderr
collider eval --live --json > report.json                    # 机器可读报告（--json 时进度静默）
collider eval --case pos_01,pos_03                        # 复现某几条（定位模型波动）
collider eval --live --repeat 3 --case pos_02             # 同一用例跑 3 次，全过才算过（量化网关抖动）
collider eval --live --stage2-prompt variants/stage2-no-examples.md --repeat 3 --json \
  > ablation-stage2.json                                  # prompt ablation；报告记录提示词 sha256/bytes
collider eval --bucket preservation
collider eval --cases internal/golden/data/bloat_cases.json   # 第六类碰撞的 3 例
```

12b. `collider audit` — 规则审计（对技能只读，只追加裁决账本）：`collider collide` 回答「哪里踩了坑」，`collider audit` 回答的是反过来的问题——**已有的规则到底有没有用**。它把本地技能里的每条 bullet 规则抽出来，逐条对照最近 N 天的真实会话裁决：`compliant`（适用且被遵守）/ `violated`（适用且被违反）/ `unobserved`（从未被触碰）。裁决必须带逐字证据，证据不在所引线程里的裁决被降级为 `unverified` 而不是被采信——和碰撞管线同一套反臆造纪律。查找表式的参考数据 bullet（色值、字体名、版本号、参数表）不可裁决——它们只可能被"用到或没用到"，永远不会被报成 `violated`/`compliant`。每线程一次 LLM 调用（`routing.collision_engine`），隐私空间照旧 fail-closed，出境文本照旧过 L1/L2。它不消费水位线、从不改写技能：是度量，不是干预。每次运行把裁决追加进本地裁决账本 `state/audit_verdicts.jsonl`（按规范化规则文本哈希归档——文本被编辑即断链重新计时，这是有意设计；坏行 fail-closed，因为错误缩短观察历史会放大裁剪权限）。`violated` 的规则带证据排在报告最前。

`unobserved` 长尾不是终点而是证据：一条规则在 **≥2 次独立审计、首末跨度 ≥7 天**中从未被遵守也从未被违反（一次 compliant/violated 即出局——被行使过就不是死重），就会作为 `unobserved_rules` 注入碰撞管线 Stage 2 的载荷（只注入仍存在于技能正文里的条款，陈旧条目不误导），成为 `rule_bloat_prune` 的合法证据基础——账本本身就是多样本证据，计入 corroboration 地板。两条诚实性约束由提示词与人审承载：因果逻辑必须如实写「死重稀释注意力预算」而非虚构伤害（从未被行使的规则不可能造成过伤害）；**保护性条款**（涉及删除数据/生产/凭证/资金的防灾难红线）仅凭 unobserved 不得删除——它们不被行使恰恰说明在起作用。

```bash
collider audit                          # 最近 7 天，全部技能
collider audit --skill systematic-debugging --days 30
collider audit --project ~/code/go-crawler --json > audit.json
```

13. `collider export [--target rulesync] [--dir .rulesync]` — 把 canonical 技能导出成 `rulesync` 的源目录（`skills/<name>/SKILL.md` + 伴生文件，前置 `targets: ["*"]`），长尾格式交给 `rulesync generate` 分发。导出前逐个过一遍与编译器同一个校验（`compile.ValidateFrontmatter`）：名字不合规范、`description` 缺失或超 1024、`compatibility` 超 500 的技能一律拒绝并指向 `collider status`——导出的是**别人的输入**，把一个规范不接受的文件写进去，等于把这个错误交给一个无法回报的读者。实测：导出后 `rulesync generate` 写出了 `.claude/skills/`、`.agents/skills/`、`.opencode/skills/` 三端，`references/` 一起带过去，`rulesync doctor` 零告警。导出文件是 0644 的项目文件，不是密钥，所以不走 0600。导出读的是全部 canonical 作用域，因为平面布局下同名的两个技能会互相覆盖，所以同名会被拒绝并点名两侧作用域。

14. `collider ignore [skill:collision_type]` — 让复核结论生效。复核屏按 `s`（本次跳过，14 天冷却）/ `i`（以后别再提）写进 `state/review.jsonl`；`collider collide` 现在会读这份账本，把已被否决的同一处摩擦压下去，同时仍列在报告 `suppressed_by_review` 里并在 stderr 提示——沉默的缺席会被误读成"干净的一轮"。`--all` 只重读轨迹，不推翻人的决定；撤销只能显式 `--remove`。

`i` 不是一键决定，它先问**范围**：`[1]` 全局永久、`[2]` 只本项目（Stage 1 没认出项目时这条选项会自动降级成全局，否则会写进一条覆盖不到任何东西的账）、`[3]` 全局但上游正文一改就重新提醒（没有缓存基线时这条不可选）。范围之后可以打一行理由。三种范围的键不同：全局决定覆盖所有项目，项目决定只覆盖自己那条路径，无项目的碰撞不会被项目决定覆盖——无法证明是同一条时宁可再问一次。上游过期型决定存下当时上游正文的哈希，`collider sync` 之后正文一变就自动重新提案；比对不成立（缺哈希）时按"该提醒"处理。

```bash
collider ignore --list                                  # DECISION / SKILL:TYPE / SCOPE 三列，全局在前
collider ignore my-debug:missing_guardrail --reason "已在 CLAUDE.md 里"
collider ignore my-debug:missing_guardrail --project /work/alpha --reason "这个仓库有自己的规则"
collider ignore my-debug:missing_guardrail --until-upstream-change --reason "等上游改"
collider ignore my-debug:missing_guardrail --project /work/alpha --remove
```

15. `collider history [skill]` / `collider rollback <skill|stamp>` — 回看应用记录与碰撞运行。给 stamp 则按该次 `manifest.json` 反向重放：覆盖过的文件逐字节还原，新建的文件删除（若已被手工改过则跳过并提示）。

16. `collider patrol` — 守护调度的一次执行：`sync` → `collide` → `audit` 轮换 → **只在有已校验碰撞或复发时才弹一次桌面通知**，从不 `apply`。**轮换审计**（`--audit-count` 默认 3，0 关闭）：每次巡逻审计最久未审的 N 个技能，让裁决账本按可预测的节律增厚而不是靠人记得手动跑——轮换状态就是账本本身（无行=从未审计=最优先，平局按字母序），不引入会漂移的新状态文件。碰撞安静不跳过轮换：审计不消费水位线，跨周缺席正是死重证据的构成材料；真正无会话的窗口则诚实不记（没发生工作就是没学到东西）并停止后续轮换，不为每个技能重复支付相同的空调用。单技能审计失败只 warn 不挂巡逻。这是"高价值才打扰"的全部实现：没有新东西（水位线全命中）是每小时的正常结果，不通知也不失败；`--dry-run` 在发请求前结束，因此也从不通知；通知发不出去只写一行 `warn` 并把结果路径打出来——发现已经在磁盘上了，通知失败不该让巡检失败。**同步失败不再中止巡逻**：防重复碰撞的是水位线而不是同步，所以 transient 网络故障降级为警告、巡逻继续用磁盘上的快照碰撞——用旧快照碰撞一周胜过整周缺席。但降级是 loud 的：通知会披露快照陈旧；即使安静的周，sync 失败也会弹一次「巡逻需要关注」通知——每周都失败的 sync 正是无人值守系统必须浮出水面的基础设施腐烂。碰撞步骤硬失败时同样弹通知——只报喜不报忧的巡逻会静默死亡数周无人察觉。

```bash
collider patrol                     # sync + collide + 轮换审计 + 通知
collider patrol --audit-count 5     # 每周多审两个技能（成本换账本厚度）
collider patrol --audit-count 0     # 关掉轮换，只碰撞
collider patrol --no-sync           # 用手上的快照跑一次
collider patrol --dry-run           # 只估成本，不发请求不通知
collider patrol --no-notify         # 跑，但不开窗口（调试/CI 用）
collider patrol --json              # 机器可读（调度器抓输出）
```

16b. `collider ui` — 原生桌面证据窗口。它重放 `state/trials.jsonl` 与 `state/audit_verdicts.jsonl`：总览、信号面板、试用规则 master-detail、单规则裁决时间线、裁决日志。信号面板另只读扫描最新 30 份 `reports/collide-*.json`，汇总 tokens、成本、验证碰撞、复发与达到通知标准的运行；报告现在携带 `usage.cost_known`，未定价或未返回 metered usage 的 remote gateway 会显示为成本未知而不是误导性的零美元，混合窗口只把已定价美元总额作为下限展示。窗口对证据账本只读；唯一会写的是自己的外观偏好 `state/ui_prefs.json`（Obsidian / Paper 蓝 / Paper 橙）。规则详情保留全文副本，列表行才使用截断摘要；裁决页可按 compliant / violated / unobserved 与项目过滤。

16c. `collider mcp` — stdio MCP server（newline-delimited JSON-RPC）。**双时代**：现代客户端（`2026-07-28` 起）没有握手，每个请求在 `_meta["io.modelcontextprotocol/protocolVersion"]` 里声明版本，服务器直接应答；声明了不支持的版本时按规范回 `-32022` 并列出 `supported`，绝不拿旧版本假装应答——那正是规范禁止的静默降级。老的 `initialize` 握手仍照常支持（`2025-06-18` / `2025-03-26` / `2024-11-05`），两种客户端各走各的路。工具面默认只读：`install_health` 返回与 `collider doctor --json` 完全相同的诊断文档（同一份 `collectChecks`，人读的和 agent 读的不会分叉）；`patrol_status` 读巡逻成功时间、报告库存、轮换访问与最新报告摘要；`trial_rules` 读试用期规则及 compliant / violated / unobserved 证据计数；`verdicts_query` 按 verdict、skill、project、rule_hash 查询裁决（默认最新 100 条，上限 500）；`signal_summary` 读与原生信号面板相同的聚合：巡逻成本/价值、试用漏斗、裁决趋势与技能热点。`promote_rule` / `rollback_rule` 复用 `trial resolve` 的同一条写入路径，但每次调用都必须在控制终端由人输入 `yes`；没有 `/dev/tty` 或回答不是精确的 `yes` 就拒绝，agent 不能替人授权。

17. `collider schedule install|status|remove` — 把 `collider patrol` 挂上定时器。macOS 写 `~/Library/LaunchAgents/com.memory-collider.patrol.plist` 并 `launchctl load -w`（launchd 只在登录时扫这一个目录，写到 Memory Collider home 下等于只跑一次就消失）；Windows 先在 `<home>/patrol.cmd` 写一个包装脚本再用 `schtasks /create /tn MemoryColliderPatrol` 挂上（`/tr` 只收一条命令行并用 Windows 自己的引号规则重新解析，带空格的路径会被拆成两个参数，所以 argv 放进 .cmd 里，`cd /d "%~dp0"` 是因为计划任务从 `system32` 起步，日志追加到 `patrol.log`）；Linux 打印一行 `crontab` 而不去改写用户的 crontab。`ProgramArguments` 里全是绝对路径——调度器的 `PATH` 不是你的 shell。 `--hour` 必须在 0-23，`--interval` 只能是 daily/weekly，`--days` 至少 1——这三条都会落进一个无人值守的定时器，参数越界不该等到第一次触发才发现。 `schedule status` 会把安装件与「本版本 install 会写的参数」对比：安装件带上了本版本不再写的 flag（例如旧版写入的 `--throttle-hours`）就报 `stale` 并提示刷新——artifact 比写它的那个二进制活得久，而一份渲染出来的 plist 里看不出哪个参数已经没人写了。

```bash
collider schedule install --interval weekly --hour 9
collider schedule status            # 是否加载、下次运行、日志大小
collider schedule install --dry-run # 打印 plist，不落盘不加载
collider schedule remove
```

实测：`plutil -lint` 通过，`launchctl list com.memory-collider.patrol` 能看到标签，`remove` 后标签与文件都消失。

18. `collider contribute [report] [--id col_001]` — 团队协作模式的反向 PR：把一条**已校验**的碰撞变成一份可以发给上游仓库的补丁。PR 正文只写抽象根因（摩擦类别、技术栈、出现次数、工具失败数）与规则本身；证据摘录、`thread_id`、项目名、`space_id` **一律不出现**，而且生成器不是在事后擦洗——只要成品里还残留任何一项，就**整条拒绝**（`the contribution still carries …; a team PR carries the rule, never the session`）。补丁是真正的 unified diff：仅当磁盘上的 base 仍与报告记录的 `base_hash` 一致时才生成（否则退回"摘要 diff"并在正文里明确标注不可直接 apply），`git apply SKILL.patch` 实测可用。

```bash
collider contribute                                       # 最新报告里每条已接受的碰撞各出一份
collider contribute --id col_001 --repo git@example.com:team/skills.git
collider contribute --dry-run                             # 只打印 PR 正文，不落盘
```

产出 0644（这是要贴进仓库的公开产物，不是密钥）：`<home>/contributions/<stamp>/<skill>/SKILL.patch` 与 `PULL_REQUEST.md`。

19. `collider contribute --pr <checkout>` — 把一条已复核的碰撞直接变成上游仓库里的一次提交：分支 `memory-collider/<skill>`，commit 只含那份 `SKILL.md` 的新正文，`gh pr create` 的 argv 先打印出来再决定是否执行。

```bash
collider contribute latest --id col_001 --pr ~/src/acme-skills            # 提交并打印 gh 命令
collider contribute latest --id col_001 --pr ~/src/acme-skills --open     # 提交并真的开 PR（公开动作）
collider contribute latest --id col_001 --pr ~/src/acme-skills --branch wip/x --base dev --json
```

四个决定：分支一律新开在 `--base` 上而不是当前 HEAD（"从你现在的位置走"会把无关提交带进公开 PR，实测在一个带 `feature/other` 的 checkout 上提交后历史里只有 `dev base` + 本次）；新分支找不到 base 就报错而不是退回 HEAD；`--open` 显式关闭，默认只打印命令——PR 是对别人仓库的公开动作；提交发生在任何输出之前，`--json` 也照做并把 `pull_request` 一并放进 JSON，否则带 `--json` 的人会写好产物却没提交。

20. `collider team pull|status` — 组织把上游清单钉在自己的仓库里（`.memory-collider/upstreams.yaml`），成员 `collider team pull` 拉取后写入 `config.yaml` 的 `upstreams` 并落到 `state/team-manifest.yaml`（0600），同时记下 commit。`team.enforce: true` 时，**任何命令**在 `upstreams` 与已拉取清单不一致时直接拒跑（exit 2），并指出是哪个字段被改、怎么回去。

```bash
collider team pull --repo git@example.com:acme/skills.git          # 接受组织清单
collider team pull --dry-run --json                               # 只看会变什么
collider team status                                             # 已拉取版本 / 漂移字段
```

判定放在 `loadConfig` 而不是某一条命令里：新加的命令不可能忘掉它，也就不会悄悄读一份团队没批过的规则集。`collider team pull` 自己走 `loadConfigUnmanaged`——把成员拉回线上的是这条命令，它必须在配置已经跑偏时仍然可用。`collider doctor` 同样不受拦截（否则坏了就没法诊断），但会打一行 `team` 检查。

21. `collider projects list|confirm|forget` — FR-3 L3 新项目首检。任何一个项目目录第一次出现时都需要被确认一次：`local`（对话永不离开本机）或 `remote`（脱敏后才可送到远端网关）。判定看的是**这一轮会不会真的出境**，不是配置里允许什么：本地网关跑，新项目自动记为 `local` 并继续（本机运行泄不出去，拦住它只会让新机器第一次跑不起来）；要连远端网关时同一项目立刻中止并点名，因为那正是需求要防的情形。`--dry-run` 同样被拦（为一次不允许的传输做预算是在误导），`--inspect-redaction` 例外——它一个字节都不发，而它读的正是"确认之前该看的证据"。**无归属线程走哨兵键**：cursor 的 composer 存储不记工作目录，其线程没有项目可归——但它们的内容在 remote 运行时照样出境。这类线程归入哨兵键 `(unattributed threads)`，与命名项目走同一个首检门：确认一次即长期生效，它的含义如实是「无归属会话可以脱敏出境」，不是为任何具体项目背书。不用 context 字段猜测归属（6/40 不可靠）——推断归属会静默放宽隐私决定。**已确认 local 的项目在 remote 运行中不再是硬中止**：它的线程在任何出境之前被扣留（watermark 不记账，之后的本地运行仍能看到），扣留逐项目点名计数并写进报告 `withheld_local_projects`——沉默的缺席会被误读成「这周没有摩擦」。审计（`collider audit`）走同一道门：裁决网关一样可能出境，redaction 不是归属。`--from-stage1` 恢复也走同一道门，且只有这道门能拦：恢复不重读线程，闸门只能看 cluster 自带的 `project_hint`。已确认 local 项目的 cluster 在 Stage 2 之前被扣留，报告用 `clusters` 计数逐项目披露（沉默的缺席会被读成「这周没有摩擦」）；没有 hint 的 cluster 归入同一个哨兵键，而不是豁免——否则一条 cluster 就会在从未被确认的情况下出境。同一个谓词（`collide.SendableClusters`）也用在 `--dry-run` 上：被扣留的 cluster 不进账单，notes 写明扣了多少——省掉的钱不解释，会被读成「这轮更便宜」而不是「这轮更安静」。


22. `collider trial harvest|classify|add|status|resolve` — 规则候选的试用期生命周期。设计前提：让人预测一条规则好不好是责任推脱——事前无人能答（证据：用户的 40 条 pending 建议挂了五天没人能判）。可回答的问题是「这条规则试用的代价是什么」。`harvest` 从 Nowledge Mem 的 preference/procedure/learning 记忆经本地 MCP 收获候选（纯本地，不出境；自动跳过已在账本里的候选）；`classify` 用廉价 extraction 网关分级——`not_rule` 丢弃（试点语料 70% 的记忆根本不是规则）、`autonomy`（移除人类检查点、授权副作用操作）永远留在人审、`additive`（加法型约束，最坏后果是多一点摩擦）可进试用，拿不准一律保守归 autonomy；分类载荷出境前过 L1/L2 脱敏。`adopt` 按归属推断（正文显式路径或最长项目目录名匹配，scratch 目录黑名单，猜不出就诚实列出）把 additive 规则**蒸馏成单行命令式**后写进项目 AGENTS.md 的 memory-collider-rules 块内试用区——蒸馏不是美容：audit 按单行 bullet 提取，未蒸馏的多行原文会截断成 hash 永远对不上账本的碎片；`add` 把 additive 规则写进 skill 的试用区（`collider-trial` 标记内）——**试用期零新增测量设施**：规则进了 skill 就是普通 bullet，现有 audit 管道自动测量它们。`status` 按 rule hash 关联审计账本展示每条试用规则的证据。`resolve` 凭证据转正或回滚。**patrol 轮换统一池**：项目与技能同池按最久未审轮换（试用规则住在项目块里，只扫技能的轮换会让试用期证据永远挨饿）。**patrol 自动 resolve**：每次巡逻在审计轮换后读账本应用不对称阈值——一条带逐字证据的 violated 即回滚（违反证据难以伪造，一次就够）；转正必须慢：至少 2 次独立审计运行、跨 ≥7 天、零违反。有动作时弹一次通知——人审计的是结果，不是预测。生命周期账本 `state/trials.jsonl` append-only，规则的当前状态是其 hash 的最新一行。

### 补充 flag 与子命令索引

以下是命令面的完整拼写索引；详细行为仍以上面对应命令段落为准。它存在的意义是让“全部 flag”这句话可以被测试约束，而不是让每个 flag 重复一遍长篇语义。

- 全局：`--home` 指定 Memory Collider home（默认 `~/.memory-collider`），影响状态、报告、快照、UI 偏好与 MCP 读取的账本位置。
- `collider init` / `collider adopt`：`--force` 允许覆盖已有配置或 canonical 副本；没有它，覆盖型操作必须拒绝。
- `collider adopt`：`--name` 覆盖 canonical skill 名（默认取 frontmatter 的 `name`）；`--normalize-metadata` 将社区技能中嵌套/非字符串的 YAML `metadata` 展平为符合 Agent Skills 规范的点分字符串键值并写入 canonical 本地副本（不修改 `cache/bases/`）。已缓存的上游基准包除完整路径外，也支持直接传 `<upstream>/<skill>` 或唯一缓存 `<skill>` 简写名。
- `collider status`：`--activation-budget` 额外测量 description 与 when_to_use 的激活预算占用。
- `collider sync`：`--diff` 只打印上游新增/修改/移除的位移，而不是逐项列出全部 skill。
- `collider collide` / `collider patrol`：`--limit` 限制每个源读入的线程数；`--max-traces` 限制真正送进模型的精选线程数；`--replay` 控制每条精选线程重放给模型的消息数。`collider collide --thread` 只审计一个 thread id，并只读能持有该 id 的适配器。
- `collider apply`：`--report` 指定报告 JSON（默认最新报告）；`--format` 是 `text` / `json` 输出格式兼容入口（新脚本应优先用 `--json`）；`--rule-target` 在 `new_rule` 提案无法推断目标时显式指定 AGENTS.md / CLAUDE.md 类规则文件。
- `collider mem push`：`--report` 指定要推送的碰撞报告 JSON（默认最新报告）。
- `collider rollback`：`--stamp` 指定恢复某个历史 stamp，而不是该 skill 的最新备份。参数既可以是历史 stamp 也可以是技能名：形如 `20261206T090000Z` 但不存在时，报的是「没有这个回滚点」并指向 `collider history`，而不是去备份列表里找一个同名技能。
- `collider ignore`：`--category` 记录封闭拒绝类别（wrong-evidence / already-covered / too-narrow / too-broad / disagree）。
- `collider eval`：`--bloat` 改跑内嵌 rule_bloat_prune 三例（与 `--cases` 互斥）；`--value` 运行 v0.6 价值质量基准套件（跨项目提纯、零报错工作流复盘、Anti-Fluff 反例与子图差分精度，支持 `--live`）；`--catalog` 指定 skill catalog；`--limit` 只跑前 N 个 case。
- `collider audit`：`--judge` 改用指定网关裁决并记录 provenance；`--limit` 限制裁决线程数（每线程一次调用）；`--no-relevance-filter` 跳过词法相关性预过滤，裁决所有线程；`--projects` 扫描所有带 memory-collider 规则块的项目。
- `collider patrol`：`--health` 只跑预算/重复规则健康检查；`--throttle-hours` 在距上次成功巡逻不足 N 小时时跳过（适合“每天触发、按周期自省”的调度）。
- `collider team pull`：`--manifest` 指定组织仓库内 manifest 路径；`--ref` 指定分支、tag 或 commit。
- `collider projects confirm`：`--privacy` 记录 `local` / `remote` 隐私级别；`--note` 记录人工确认理由。
- `collider trial classify`：`--input` 指定候选 JSONL。`collider trial harvest`：`--out` 指定候选输出 JSONL（默认 stdout），`--limit-per-type` 限制每类 memory 读取数。`collider trial adopt`：`--global` 把无项目认领的候选收进全局 user-preferences 通道。`collider trial resolve`：`--promote` / `--rollback` 按 rule hash 显式转正或回滚。
- 紧凑写法展开后的完整子命令拼写：`collider projects confirm`、`collider projects forget`、`collider trial classify`、`collider trial add`、`collider trial status`、`collider trial resolve`、`collider trial adopt`。

## 四端编译契约

| 目标端 | 写入位置 | 规则 |
|---|---|---|
| `claude_code` / `agents_standard` | `<path>/<name>/SKILL.md` + `references/` | 按 [Agent Skills 规范](https://agentskills.io/specification) 校验 frontmatter：`name` 只允许小写字母/数字/连字符且首尾不得是连字符、≤64 字符；`description` 必填且 ≤1024；`compatibility` ≤500；`metadata` 必须是 string → string。外部软链接默认跳过，绝不写别人的包缓存 |
| `agents_md` / `CLAUDE.md` | `<path>` | 只改 `<!-- memory-collider:begin id="..." hash="..." -->` 围栏内；默认 `guardrails_summary` ≤300 tokens，超预算按行截断并注明全量在 `canonical/` |
| `cursor` | `<path>/<name>.mdc` | 强制 `description` / `globs` / `alwaysApply: false` / `managed_by: memory-collider`；无该标记的文件不动 |
| `nowledge_mem_mcp` | `http://127.0.0.1:14242/mcp` | 已绑 `skill_id` → `propose_skill_improvement` + `suggest_skill_check`；新 skill → `create_skill`。全部交 Mem 审批 |

围栏外的手写内容永远原样保留；同一个围栏重复编译是幂等的（内容相同即 `skip`）。

校验只拒规范的越界：规范允许的 `my--skill` 这类连续连字符是合法的，而规范未定义的可选字段（`license`、`allowed-tools`）在编译时逐字节保留、不被解析或改写——`metadata` / `compatibility` 会解析，但只为校验边界，产出文件仍是原文。

上游技能自己也可能越界——实测 `anthropic-skills` 的 `claude-api` 解析后 `description` 是 1068 字符（上限 1024，YAML 折叠标量，按行量不出来）。这种情况下编译会被拒绝，`collider doctor` 会点名是哪个文件、超了多少。本工具不改写上游字节：把上游正文剪短再编译，等于本地悄悄发布了一份与上游不同的副本，下次 `sync` 还会推翻它。所以修复属于上游——订阅修好的版本；或者你确实要这份技能，就 `collider adopt` 一份本地副本，从此它归你维护（`doctor` 会转而在 canonical 里检查它）。

`agents_md` / `CLAUDE.md` 是围栏块而不是 skill 目录：只有 `name` 与 `description` 能进围栏，`allowed-tools`、`license`、`metadata`、`compatibility` 在围栏里没有位置。需要它们随文件走，就用 `claude_code` / `agents_standard` 目标——这是目标端形状决定的，不是字段丢了。


## 关键不变量

- 配置里永远不存明文密钥：远端网关 `api_key` 必须是 `${ENV_VAR}`，`${VAR}` 只在内存展开。
- `<!-- memory-collider:preserve:start/end -->` 之间的内容是禁区：补丁命中保护区、或把新区块插进带保护区的章节，一律拒绝。
- 补丁只用结构化操作（`append_to_section` / `prepend_to_section` / `insert_section_after` / `replace_block` / `update_frontmatter` / `create_file` / `delete_block`），从不生成行号 diff；`old_text` 必须逐字命中。
- 同一规则重复提案会被拒绝，重复运行不会把 skill 越写越胖。
- 上游不可达只影响该订阅，其余照常；不写目标文件、不改 skill 也能 `--dry-run` 走完全程。
- 同一会话被 Nowledge Mem 与 Claude Code 日志同时记录时按 Session UUID 合并：保留 Mem 的 Space 元数据，采用本地 JSONL 的真实 `is_error`；合并结果写进报告的 `dedupe`。
- 预算是硬闸：`max_tokens_per_run` / `max_remote_cost_usd` 在发请求前算账，超了就中止而不是发完再报错；成本闸只对非本地网关生效。启用 `max_remote_cost_usd` 的 remote gateway 必须配置 `pricing_per_1m`；缺价格不是"按零成本放行"，而是调用前 fail-closed。`max_remote_cost_usd: 0` 是明确的 token-only 运营模式。
- `privacy_spaces` 为空是合法的单 space 模式：它只表示没有额外命名的 space 被强制锁本地，项目级 first-seen local/remote 闸门仍然生效。只有当 Nowledge Mem / trace adapter 真使用多个 space，且某些 space 永不出境时，才需要把它们列入 `privacy_spaces`。
- `collider init` 不写宿主目录；只有在 `collider trigger install` / `collider apply` / `collider adopt` 时才落到 `~/.claude/skills` 等位置。
- 运行期日志不含对话原文与请求体；只有显式 `--debug-unsafe` 才会把（已脱敏的）请求体打到 stderr，并先打印一行警告。
- Nowledge Mem 的 `thread_search` 会忽略 `offset`（实测 offset 0 与 50 返回同一页 50 条），分页必须按 `thread_id` 去重并在没有新条目时停止，否则巡检会无限循环。
- `rule_bloat_prune` 是第六类碰撞（v0.2）：判定前提是**本地正文已有该规则、只是被冗余/矛盾淹没**，且补丁必须至少含一个真正缩减正文的操作（`delete_block` 或更短的 `replace_block`），否则门禁以 `bloat_without_prune_op` 整条丢弃——只增不减的"精简"会让规则集永远膨胀，正是这个类型要防的事。
- 一次写入只留一个 stamp：`canonical/` 与所有目标端的改动、备份与 `manifest.json` 由同一次事务记录。早期 `apply` 与 `installSkills` 各取一个 stamp，`collider rollback <stamp>` 于是只能还原一半，且留在盘上的是被改过的那一半。
- 状态与目标文件一律原子写：同目录临时文件 → `fsync` → `chmod` → `rename`（跨文件系统 rename 不原子，所以临时文件必须建在目标旁边）。写命令（`apply` / `adopt` / `sync` / `rollback`）先拿 `state/run.lock` 单飞，持有进程已死则把残骸清掉再试；`--dry-run` 不取锁——它一个字都不写，而预览最需要的时候正是另一次运行还在跑的时候。
- 目标端乐观锁有两道，分别防两件事：报告里的 `base_hash` 防"生成报告之后被人改过"，`state/written.json` 防"上一轮之后被 collider 写过的文件又被手改"（`was edited by hand since collider last wrote it`）。第二道只对整文件覆盖的目标生效；围栏块注入按定义保留围栏外每一行，对它说"拒绝"只会让人无法推进。
- 伴生文件的执行位跟着 skill 走：`AssetSet` 记住来源 `mode`，`scripts/check.sh` 到目标端仍是 `0755`；`shebang` 或 `.sh/.bash/.py/.command` 缺 mode 时按 `0755` 兜底。可执行文件在没有 `upstreams[].security.allow_scripts` 时拒绝编译（`scripts_require_explicit_approval`）——静默改成 `0644` 会让一个能跑的 skill 变成一段读得懂但跑不起来的文本。
- 读错误不是"文件不存在"：`EACCES` 之类必须变成 `refuse`，否则一条读不了的 `AGENTS.md` 会被当成空文件、用围栏块整个覆盖掉。
- `--dry-run` 是同一份计划的预览：走同一条 `stage` 路径但不落盘、不分配 stamp、不写 `state/written.json`；被拒的目标也照样出现在计划里，否则"这一次不行"要等真跑一次才知道。
- 一次运行里任何一个目标被拒，退出码就是 2：部分成功的 run 报 ok 会让脚本把"没写进去"当成"已经生效"。
- 报告里的 `path` 不是一个可以随便相信的输入：非 `new_rule` 的补丁必须落在 `<home>/canonical/` 之内，越界一律拒绝并点名目标。报告是文件，可以被手改或转手，而 `apply` 走的正是本工具唯一承诺「已验证补丁」的那条写入路径。
- `collider rollback` 同理：被手改过的文件会**保留原样**并逐条打出 `skipped`，只要有任何一个没被回滚，退出码就是 2。留在盘上的那些正是有人动过的东西，静默退出 0 会让脚本把「回滚了一半」当成「回滚完了」。
- 以退出码 0 结束但什么都没做的那些安静结果用另一种前缀写出来：`NOTE:` 只标 `nothing new`、`nothing to audit after privacy withholding`、`--project` 一条都没剩这类正常空跑，`ERROR:` 只配非零退出码。否则按 stderr 里的 `ERROR` 分页的巡检，会在安静的一周里误报。
- Stage 2 之前先问账本：`Options.Suppressed` 让被全局 ignore 的技能连请求都不发。只有全局决定能在预过滤里说话——项目决定要等验证之后、项目已知时才应用，否则一次误 mute 会同时盖住所有仓库。
- 引用必须出现在它声称的那条线程里：`citation_not_in_thread:<id>` 不是形式检查，Stage 2 只拿得到本 Space 桶的线程文本，quoting 邻桶的对话就是越界。
- 报告是一对文件：`reports/collide-<UTC>.json` 与同名 `.md`，由同一次写入派生，所以人读到的那条碰撞一定也能被 `collider apply` 找到；`.md` 写失败只降级（JSON 才是契约），不会把一次跑完的碰撞变成错误。
- 报告里的 `patched` 可以为空，`patch_ops` 才是契约：`collider apply` 在正文缺失时把 ops 重放到磁盘上的当前字节；若 ops 也落不下去，就**拒写并保持原文件不动**——早期版本会照着空字符串写盘，把技能内容清成 0 字节。
- 补丁操作的一级键就是提示词里的键：`file` / `section_heading` / `after_heading` / `heading` / `search` / `replace` / `updates`。Go 结构体若改成 `path`/`section`/`old_text`，模型每一条合规回复都会解成空操作，被护栏记成 `patch_apply_failed`——整套补丁因为一个拼写而丢失，2026-11-26 的 Golden 复盘就是这么抓出来的。
- `state/outcomes.jsonl` 的 `at` 必须是 RFC3339：`history/<stamp>` 是目录名（`20261126T071454Z`），拿去和对话时间戳比大小永远失败，复发就永远测不出来。
- 复核账本只追加不改写：某个身份"现行"的决定永远是最新那条，因此 `--remove` 是追加一条 `accepted` 而不是重写文件；`ignored` 不设过期，`skipped` 默认 14 天冷却。
- 复核账本的身份带范围：全局是 `skill:type`，项目是 `skill:type@project:<path>`（路径原样保留，两个只差大小写的目录就是两个项目）。全局决定覆盖所有项目，项目决定只覆盖自己那条，**无项目的碰撞不被项目决定覆盖**——无法证明是同一条时宁可再问一次。`i` 在复核屏里必须先选范围再落账，因为"以后别再提"和"在这个仓库里别再提"是两种承诺。
- 范围与过期是账本字段而不是文案：`scope` / `project` / `until` / `upstream_hash` 缺省即"老的全局永久决定"，所以旧账本原样继续生效。上游过期型决定存的是上游正文的哈希，比对不成立（任一侧为空）就按"该提醒"处理。
- `--filter` 的键是闭集且拼错要报错：静默忽略一个打错的键会让一条 CI 过滤器从"只放行高危"变成"全部放行"，而两次运行的输出看起来一样。
- 双源适配器都读了：`--days` 同时拉 Nowledge Mem 与 Claude Code JSONL；模型侧只读每条线程最新的 `--trace-window` 条消息，因为真实摩擦集中在尾部而长线程首页是寒暄。
- 已消费的线程记在 `state/watermarks.json`：同一批旧对话不会因为 `--days` 滑动而被重复抽取，`--all` 才重读。
- `local_sources.*.enabled: false` 必须真的停止读取：配置里关掉 Nowledge Mem 却仍去查它，是一个用户在自己的配置文件里查不出来的隐私承诺。
- 巡检只在**已校验**的碰撞或复发出现时才打扰人；`patrol` 从不写目标文件，也从不因为通知失败而失败。
- launchd 定时器只认 `~/Library/LaunchAgents`，与 Memory Collider home 无关；`ProgramArguments` 必须是绝对路径。
- `schtasks /tr` 的一条命令行会被重新解析，所以 Windows 的计划任务指向 `patrol.cmd` 而不是直接指向二进制；`%` 在 .cmd 里即使加了引号也会展开，必须写成 `%%`。
- `--json` 是契约而不是开关：设了它，stdout 只放一份 JSON 文档（`writeJSON` 是唯一出口），进度与警告一律走 stderr，结果为空时也要有文档（`[]` 而不是 `null`，也不是一句"没有可推送的内容"）。两次真实事故：`collider patrol --json` 把 `collider sync` 的进度表混进了文档；`collider mem push --json` 在零计划时只打了一句话，于是恰好在它被写出来的那些 run 上，`| jq` 拿到的是散文。
- `collider apply --json` 在"没有可应用的碰撞"和"`--filter` 没匹配到"两种情况下也各输出一份 `outcomes: []` 的文档（后者附带 `error` 字段）并返回退出码 2：脚本不能因为报告恰好是空的，就在那天拿到另一种输出。
- 复核屏有三种离开方式：`[s]` 保存并退出、`[d]` 放弃并退出（`collider apply` 随后打印 `review discarded: nothing was written and no decision was recorded` 并返回 0）、`[c]` 返回继续看。`esc` 与 `q` 同义——让"看起来最安全的键"变成破坏性的那个是设计错误。
- 没被看过的条目是 `pending`，不是 `skipped`：把 `Pending` 记成跳过等于替没读它的人静音 14 天。
- `mode: propose_only` 只发提案、不发 `suggest_skill_check`：检查在 Mem 里是另一种对象、走另一套评审，越过这个设置就是做了配置禁止的事。绑定表按作用域查（`global` / `project:<id>`），项目技能查不到自己的行会被当成"Mem 还不认识它"并重复 `create_skill`。
- 终端宽度按显示宽度算（`mattn/go-runewidth`）：CJK 占两格，按 rune 折行会让双栏错位；`wrap` 先按空格贪心，超宽 token（整句中文、长路径）才硬断，且不截断内容。窄于 68 列时列表强制走紧凑行。
- 组织清单在 `team.Parse` 就要过 config 级的 upstream 校验（git 要 url、local_dir/okf 要 path、type 必须是四者之一）：清单原样落进 `config.yaml`，而 config 每次加载都校验——坏清单会把成员锁在 `collider team pull` 外面，那是唯一能修它的命令。
- Windows 通知走 PowerShell + WinRT ToastNotification（`-NoProfile -NonInteractive -WindowStyle Hidden`）；标题与正文按 **PowerShell 单引号字面量**转义（`'` 双写、U+2018–U+201B 折成 ASCII `'`），XML 交给 `CreateTextNode`。只替换 `& < >` 的写法既躲不过 `'` 注入（`'; calc; '#` 会闭合字符串），也会让弹窗显示 `&amp;`。
- 团队 PR 只带规则，不带会话：`collider contribute` 对残留的证据摘录/线程 id/项目名/space id 是**拒绝**而不是擦洗；补丁只在 base 哈希仍匹配时才是可 apply 的真 diff。
- 团队清单的强制点只有一个：`loadConfig`。在那里拦一次，所有命令都拦；在那里漏一次，所有命令都漏。
- 清单里出现未知字段、缺 `name`/`type`、重复名、版本不符，一律拒收：这是一份多人共用的契约，一个拼写错误必须当场失败，而不是让某个人少读一个上游。
- 统一 diff 的行数要和 git 一致：文件末尾的换行是"结束最后一行"，不是"多一个空行"；少数一行会让 `git apply` 拒绝一份本来正确的补丁。
- 新项目首检的判断标准是"这一轮会不会真的出境"，不是"配置允不允许出境"：本地运行给未知项目记 `local` 并继续，远端运行则中止并点名——两种结果都写进 `state/known_projects.json`，只有前者需要落盘。已确认 local 与未确认不同：问题已有答案，所以 remote 运行扣留其线程并逐项目大声披露，而不是拒绝为其他所有项目作答。
- `state/known_projects.json` 损坏是**错误**而不是空表：悄悄忘掉全部确认，会在一次写入被打断后立刻把一个已锁定本地的项目重新发出去。
- 项目目标的 `path` 相对 `scopes.projects[].root` 解析，不相对进程 cwd：`./AGENTS.md` 落进仓库是配置的承诺，落进"恰好在这个目录里跑 collider"的目录则是一次没人同意的写盘。配置里的相对路径本身不被改写（解析是视图，不是重写），所以配置文件仍然可搬。
- 编译按 `(skill, scope)` 配平：全局 skill 只进全局目标，项目 skill 只进自己项目的目标。让全局 skill 顺便铺进每个仓库，会让一次 `collider apply` 往所有配置过的仓库写文件；让项目 skill 进全局目标，正是设计契约禁止的跨作用域提升。
- 项目 `id` 是 `canonical/projects/` 下的目录名，不是自由文本：`/`、`\`、`.`、`..` 在配置校验时就拒绝，否则一个拼写错误决定文件落在哪里。
- 作用域只有一份映射：`canonical/<scope>` 由 `skill.CanonicalDir` 决定（`project:<id>` → `canonical/projects/<id>`），adopt / apply / rollback / export 都走它。两处各写一遍字符串拼接，就会得到 `canonical/project:demo/` 这种谁也读不到的目录。
- `target_scope` 的空值表示"没有主张"，不是"主张 global"：老报告和老提示词不写这个字段，若按 global 处理，每一条都被判成跨作用域提升而被整条丢弃。
- `--project` 只认绝对路径型 `project_hint`：Claude Code 记 cwd，opencode/Nowledge Mem 记人写的标题，标题永远不参与匹配，否则一句"修 crawler"就把无关会话算进这个项目。
- 导出的布局是平的（`<dir>/skills/<name>/`），两个作用域同名 skill 会互相覆盖：重名时拒绝并点名两个作用域，而不是让后写的那份静默赢。
- **`symlink_policy` 三态**：`skip_with_warning`（默认，外部符号链接一律不动）、`follow_canonical`（仅当链接指向自己的 `canonical/`，此时对方即源）、`copy_detach`（摘掉链接写一份自己的副本）。未知取值是配置错误，不是静默默认——这个字段决定是否穿透链接写进别人的目录，写入侧先 `os.Remove` 链接再写，绝不通过链接写。
- **复发会改变 Stage 2 的答案**：`state/recurrences.jsonl` 里的「补丁后同款摩擦又出现」按技能折叠成 `recurred_after_fix` 注入载荷；带这个键的技能不允许再提同类的「加一条规则」，要动加载时机（`description`/`globs`）或给出脚本，写不出「上次为什么没拦住」就返回空。
- **`outcomes.jsonl` 记 `scope` 与 `friction_category`**：前者区分「全局有效、单仓库失效」，后者说明错过的是哪一类摩擦。
- **两套提示词是一份契约**：`internal/collide/prompts/` 与 `phase0/prompts/` 必须逐字节相同（`TestPromptsMatchThePhase0Copy` 钉住），提示词只描述语义、不写任何一侧的载荷键名。
- **`references/*.md` 可以新建，不能替换**：`create_file` 是唯一对伴生文档有效的原语，路径必须是 `references/<名字>.md`；已存在的同名文件会被拒（`companion_file_exists`），因为 `create_file` 的意思是创建。`scripts/` 永远不经过补丁——那是编译期审批门禁的地盘。
- **`## Local Overrides` 是保护区的第二种写法**：与 `<!-- memory-collider:preserve:start -->` 等价，整节（含标题、含其中的子标题）只读；`## 本地覆盖`、大小写与结尾冒号都认。
- **保护区只增不改**：补丁可以在没有保护区时新加一节 `## Local Overrides`（那是在声明新保护区），但既有区块必须逐字节原样留在原处。
- **`scopes.projects[].spaces` 是隐私声明，不是注释**：`collider collide --project` 只读该作用域声明且 `local_sources.nowledge_mem.spaces` 也列出的 Space；声明了后者没有的 Space 直接报错（读零条会被当成「这个项目没有摩擦」）。`--space` 仍然覆盖声明。
- **`fallback_working_memory_path` 真的会读**：Mem 的 `mcp_url` 为空、或该 Space 当天没有 Working Memory 时，改读这个文件（默认 `~/ai-now/memory.md`）。文件不存在是常态、不告警；存在但读不了才告警。


## 与 magpie library 协同（可选）

如果你用 [magpie](https://usemagpie.ai) 的 library 分发技能到各 agent，Memory Collider 的补丁可以直接打到 library 的 canonical 副本，借助 magpie 的 router symlink 即时传播到所有 agent（`.skills/<name>` 是指向 library 的符号链接，已实证）：

```yaml
scopes:
  global:
    targets:
      - type: agents_standard
        path: "~/.config/magpie/library/skills"
```

五条操作约束：

1. 只补丁 library.json 中**已注册**的技能；新技能先在 magpie 侧添加
2. 永不写 `library.json` 或 magpie 的其他私有状态——它既是 magpie 的状态机，又含明文 token
3. 补丁写入后 magpie 会判定「本地编辑」并冻结该技能的上游自动更新——这是预期行为：上游协调从此由 Memory Collider 的三路合并接管
4. copy 模式分发的 agent（如 claude-desktop）不会即时收到补丁，需在 magpie 重新分发
5. 若补丁莫名失效，`collider patrol` 会检测到漂移（magpie 手动解冻会覆盖补丁）

