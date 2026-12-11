# Changelog

用户可见的行为变化。提交历史在 `git log`。

## Unreleased

## 0.7.0

`v0.7.0` 完成了向 **「外部方法论对撞（External Methodology Collision）」** 北极星的全面回归与端到端实测验证，打破个人记忆与纯向内自复盘的局部最优陷阱：

- **真实社区外部包兼容与一级分拣入口 (`collider retro --upstream <pack>`)**：
  - `internal/skill.ParseExternal` 与 `LoadBases` 在保持 `canonical/` 严格 Agent Skills 规范的同时，对只读外部社区包容忍嵌套 YAML `metadata`（如 `samber/cc-skills-golang` 的 `metadata.openclaw`），不再静默丢弃合法技能；6 个真实社区包（`anthropic-skills`、`superpowers`、`mattpocock-skills`、`trailofbits-security`、`golang-skills`、`swiftui-pro`）全部 6/6 解析通关。
  - `collider retro --upstream <pack>` / `--benchmark <path>` 升格为一级入口，无需再附带冗余 `--full`。
  - **大包自动分批分拣 (`internal/retro`)**：超过 16 个技能的大型社区包（如 46 技能 `golang-skills`）自动按 `16 技能 × 900 字紧凑摘要` 分批运行并经 Anti-Fluff 门禁去重合并，在默认 150k token 预算内稳定跑通且 0 超时。
- **选择性收编与上游感知三路进化 (`collider adopt` / `collider retro --emit-report` / `collider collide`)**：
  - `collider adopt` 支持直接传 `<upstream>/<skill>` 或唯一缓存 `<skill>` 简写解析（多包重名时 fail-closed 退出码 2 并列出全部候选）。
  - 新增 `collider adopt --normalize-metadata` 显式展平社区包嵌套 `metadata` 为符合 Agent Skills 规范的点分字符串键值并写入 `canonical/`（不动 `cache/bases/`，默认仍严格拒收并给出清晰提示）。
  - 导出 `patch.IsOverrideHeading` 并加固 `internal/retro/evolve.go`，三路升级完整跳过 `## Local Overrides`、`## Local Overrides:`、`## 本地覆盖` 及其子标题保护区。
  - 修复 Stage 2 门禁在真实摩擦簇上的高置信度误杀：将单行规则与 `supersedes` 逐字引用上限统一调整至 280 字符、`supersededRuleMatches` 兼容省略前导 `"- "` 的逐字前缀，并同步修正 `stage2_collider.md`（`phase0/` 与 `internal/collide/` 逐字节一致）禁止对 `unresolved` 或缺失 `excerpt` 强制输出 `supersedes`。
- **Subgraph OKF 跨端适配器与同伴包回环 (`collider subgraph` / `internal/upstream`)**：
  - `collider subgraph export` 新增 `--include-skills`，按切片条件过滤并脱敏导出匹配的全局 canonical 技能（自动排除 `user-preferences`，全量过 L1/L2 脱敏与 public-hygiene 硬门禁）。
  - `upstream.LoadOKF` 遍历包根目录时自动跳过生成的 `adapters/` 目录，彻底消除同伴包回环同步时的重复/遮蔽告警。
- **保留的轻量工具与安全加固**：
  - 保留零配置、零持久写入的本地预览辅助模式（`collider retro --input / --stdin / --current-project --source opencode`，含中段返工提取、逐字单字段引语门禁与防 rubric 复读门禁）；实证证伪并正式归档纯向内单步复盘与 raw PR 转静态 lint 两条偏航路线（详见 `docs/ROADMAP.md` `P3`）。
  - 修复 `collider audit` 跨技能全局规则重索引导致的裁决碰撞问题；Go 工具链升级至 `1.27.5`；中英文 `README.md` / `README.zh.md`、参考手册与脱敏端到端样例全面对齐北极星。

## 0.6.0

`v0.6.0` 是 Memory Collider 的北极星重校准版本：在完整保留 `v0.5` 隐私 fail-closed、L1/L2 脱敏、上游静态安全扫描与事务回滚底线的前提下，把核心能力从“报错补丁”升级到 **Layer 2 跨项目图谱合成 / 子图交换** 与 **Layer 3 外部基准认知碰撞**。

- **图谱优先 Nowledge Mem 适配器 (`internal/mem`)**：新增只读、按空间隔离的 `GraphSnapshot`（`communities`、`crystals`、`bridges`、`evolves`）拉取与优雅降级；为 Stage 2 注入结构化图谱简报；所有远端发送前强约束 `SendableGraphSnapshot` 隐私拦截与 L1/L2 脱敏。
- **跨项目方法论合成 (`collider synthesize`)**：直接消费图谱高阶抽象提炼跨 ≥2 独立项目的通用工程原则；内置可移植性硬门，单项目规则自动路由到 `project:<id>`，泄漏项目私有细节（绝对路径、私有包名、内部校验码等）的候选自动拦截。
- **外部基准驱动的认知碰撞与四桶分流 (`collider retro`)**：复用 6 源轨迹适配器（Nowledge Mem、Claude Code、OpenCode、Cursor、Devin、OMP），显式纳入零报错顺畅会话；支持 `--benchmark` 与 `--upstream` 四桶渐进引入分流（`already_internalized` / `high_value_gap_pilot` / `heavy_needs_adaptation` / `not_applicable`）、结构升级阶梯建议、防废话静默闸门，以及面向大上游包的正文预算裁剪（安全扫描与依赖分析仍扫全文）。
- **渐进试点生命周期与手动调用保护**：上游订阅支持 `role: benchmark | pilot | active | ignored`，`benchmark` 仅作只读参照池不批量编译、不进常规 audit 轮询；显式声明 `disable-model-invocation: true` 的手动触发 skill 不再被误判为 `trigger_mismatch` 或 `unobserved`。
- **技能包依赖图与跨端可移植性分析 (`internal/skill`)**：静态解析 sibling 链接、`agents/`、`scripts/`、插件及单一宿主路径耦合，在 `retro` / `subscribe` / `sync` 时提前预警断链与宿主绑定风险。
- **子图 OKF 导出、多端适配器打包与跨语言差异对比 (`collider subgraph`)**：支持按社区/标签/实体切片并经脱敏与公共卫生硬门导出标准 OKF 包及 `.claude/skills` / `.cursor/rules` / `AGENTS.md` 多端适配器；`collider subgraph diff` 支持零成本确定性对比与 `--semantic` 中英跨语言语义对齐。
- **图谱感知的上游三路演进 (`collider retro --emit-report` / `--apply`)**：以 `Base × Upstream × Local(Preserve Zones) × Graph/Sessions` 四维融合生成结构化升级补丁，已在本地（含中英跨语言）践行的上游新增条款自动静默；支持复核应用与 `collider rollback` 一键回退。
- **价值质量评测门禁 (`collider eval --value`)**：新增覆盖跨项目合成纯度、零报错认知跃迁、防废话负对照与子图交换准确率的 4 维价值基准套件并接入 CI。
- **网关 `reasoning_effort` 支持**：`config.yaml` 网关配置新增可选 `reasoning_effort`（`none | minimal | low | medium | high | xhigh | max`），在 `openai_compatible` 请求体中自动透传，显著缓解推理模型在长 JSON 输出上的过度思考超时。

## 0.5.52

- `doctor` 不再对「被 enforcement 完全卡住」的安装报通过。实测 `team pull` 全流程（真实 git 仓库）：拉取、drift 检测、`team status` 都正常，drift 时 `sync` 被正确拒绝（退出 2）、`collide` 也跑不了（退出 1）——但 `doctor` 的 team 行只是 **WARN**、整体退出 **0**。`checkTeamManifest` 本来就按「enforce 团队无法启动的状态」把「清单损坏」判为 fail、把「清单缺失」判为 warn，唯独 drift 留成了警告，于是诊断对一个什么都干不了的安装说了「还好」。现在 enforcement 开启时 drift 为 fail 并点名 `collider team pull`；enforcement 关闭时同样 drift 仍是 warn，因为那时确实没被拦。

## 0.5.51

- 原生窗口里，时间戳无法解析的裁决行不再**无声地**从两个视图消失。`audit_verdicts.jsonl` 读一遍、算三处：这类行会计入每规则总数和日志，却进不了趋势图和技能表——读者真正会看的那两处。同一本账算出两个数，差在哪没人说。本机现有 1385 行全部可解析，所以还没咬到；但这与「把二进制固定住」「静默跳过账本行」是同一形状。现在会被计数并写进 `Snapshot.Warnings`，点名它缺席哪两个视图。

## 0.5.50

- `patrol` 失败时现在会写进 `reports/patrol.log`。它以前**从不自己写日志**，只往 stderr 打印、依赖调用方重定向——而重定向只在 launchd/cron/任务计划启动它时才存在。手动跑、诊断重跑、终端里的 `collider patrol` 失败后**不留任何痕迹**；更矛盾的是失败通知正文写着「see reports/patrol.log or rerun」——让人去查一条从未写下的记录。成功进日志、失败不进，而失败恰恰是唯一需要日志的场景。

## 0.5.49

- **回退 0.5.48 的符号链接解析——它本身就是 bug。** 当时按「链接可能失效」的推断改成 `EvalSymlinks`，但对着真实包管理器实测正好相反：brew 链接指向 `Caskroom/<name>/<version>/<binary>`，而**每次升级都会删掉旧版本目录**（本机实测：升级后 `Caskroom/memory-collider/0.3.3/` 已消失，只剩 `0.5.47/`）。解析写出的路径**必然**在下次升级时失效，比不改更糟。真正稳定的是入口链接 `/opt/homebrew/bin/<name>`，brew 会重指它且它长存。现在写回「调用时的路径（绝对化、不解析）」，并用一个模拟升级的测试锁住：删旧目录、建新目录、重指链接，断言写下的路径依然可用。

## 0.5.48

- `collider schedule install` 现在把**真实二进制路径**写进定时器，而不是符号链接。实测确认：`os.Executable` 返回进程被调用时的路径——通过链接调用它就报链接，只有 `EvalSymlinks` 才给出目标。包管理器把 `bin/<name>` 指向版本化目录，升级时重指该链接；若 plist 记的是链接路径，下次升级后 launchd 仍认为标签已加载、却永远 exec 失败。

## 0.5.47

- 修掉 `schedule install` 的文案：「runs every weekly at 09:00」——`daily`/`weekly` 是键名不是句子成分，现在读作 `every day` / `every Monday`，两条安装路径（launchd 与 Windows 任务计划）都改。

## 0.5.46

- `collider schedule status` 会指出**安装的定时器已经过期**。数据侧的发现：本机 patrol 日志连续五次 `last successful run … (< 144h throttle); skipping`——安装的 plist 是 2026-12-04 由旧版二进制写的，写着**每天 09:00** 触发，却带着本版本 `install` 已不再写的 `--throttle-hours 144`，实际变成约六天跑一次；而 status 只印了 `loaded: yes` 和一份原始 plist。现在 status 把安装件的 flag 与「本版本会写的」对比，多出来的逐个点名，并说明那个 throttle 对实际频率的影响；参数一致时明确说「与本版本一致」。`--days` 的差异不算过期——那是安装时的选择，不是旧二进制留下的。

## 0.5.45

- 原生证据窗口不再把「读不出来」显示成「没有数据」：`LoadSnapshot` 以前静默跳过无法解析的行，于是坏掉的 `trials.jsonl` / `audit_verdicts.jsonl` 渲染成空面板——和「这台机器什么都没跑过」看起来一模一样。现在无法读取的行会被计数、点名到 `Snapshot.Warnings`，并在总览页渲染出来。CLI 侧（`doctor`、`outcome`）早就会点名这些文件，缺的只是窗口这一处。

## 0.5.44

- `collide` 不再把「没有簇」说成「技能召回为空，去检查 sync」。两个不同状态走过同一个分支：有簇但没召回任何技能（原提示正确），以及**根本没有簇**（recall 压根没跑，目录多半没问题）——后者最常见于恢复一份 0 簇的 checkpoint，而提示会把人送去查上游快照。现在 0 簇会如实说「checkpoint/Stage 1 没有簇，因此没有召回，Stage 2 无对象可碰」。

## 0.5.43

- 外部规范核对从「记得去查」变成会过期的记录：`docs/spec-versions.json` 记下本工具所讲的协议版本、来源 URL 与**最后阅读日期**。`TestSpecVersionsMatchTheCode` 在记录与代码不一致时失败；`TestSpecVersionsAreFresh` 在记录超过 90 天未更新时失败——**过期的记录和错误的记录是同一种失败**，都意味着没人再看。失败的提示直接给出该重读的 URL 和该改的字段。`collider doctor` 同时新增一行，报告这个二进制讲哪些版本（连接被拒时能立刻回答「为什么」）。

## 0.5.42

- **`collider mcp` 支持 MCP 的现代协议（双时代）**。规范已经在 `2026-07-28` 换成「没有握手」的形态：每个请求在 `_meta["io.modelcontextprotocol/protocolVersion"]` 里声明版本，服务器不支持的版本**必须**回 `UnsupportedProtocolVersionError`（`-32022`，`data: {supported, requested}`）。此前服务器是纯 legacy 且**忽略 `_meta`**——现代客户端会被用旧版本静默应答，这是规范明令禁止的降级。现在：声明 `2026-07-28` 的请求直接服务（无需握手），未知版本回 `-32022` 并列出支持的版本，`_meta` 缺失时仍走原来的 `initialize` 握手。两个方向都有测试，反向验证过。

## 0.5.41

- 路线图与发版记录对齐：十二个已发版的条目此前没有打勾（版本号只写进了 PR 描述），于是 `docs/ROADMAP.md` 把已经发布过的活儿显示成待办——按它做进度汇报会得到错误结论。现在每条 `## P` 标题都带 `✅ shipped x.y.z`，并加了一个测试：任何一条没标版本就构建失败。

## 0.5.40

- **`collider apply` 不再写到报告指定的任意路径**。报告的 `path` 此前被逐字采信：一份 `path` 指向 `/tmp/victim.txt`、`base_hash` 与之匹配的报告，会把那个文件换成报告里的 `patched` 文本。报告是文件，可以被手改或转手，而 `apply` 走的正是本工具唯一承诺「已验证补丁」的写入路径。现在非 `new_rule` 补丁必须落在 `<home>/canonical/` 之内，越界一律拒绝并点名目标、原文件不动、退出码 2。边界本身有测试：`canonical-evil` 这种前缀陷阱、`../` 穿越、绝对路径都算越界。

## 0.5.39

- `collider rollback` 区分「回滚点不存在」与「技能没有备份」：形如 `20261206T090000Z` 但没有 manifest 的参数，此前会掉进技能分支，报成 `no backup for skill "20261206T090000Z"`——让读者去备份列表里找一个叫这个名字的技能。现在报「没有这个回滚点」并指向 `collider history`；真的技能名仍走原来那句，因为那是另一种错误。

## 0.5.38

- `collider schedule install` 现在校验 `--days`：此前 `--hour` 与 `--interval` 都有边界检查，只有它没有，`--days 0` / `--days -3` 会把 `0` 写进 launchd/cron 配置。那是个无人值守的定时任务，而「窗口」没人定义过——一个什么都不读的调度比没有调度更糟，它会永远报告安静的一周。

## 0.5.37

- `collider schedule install --days` 的 `--help` 不再把一个命令印在参数位上。pflag 会把 usage 字符串的第一个词当作参数名，于是「trace window handed to `collider patrol`」被渲染成 `--days collider patrol …`——读者被告知要跑一条命令，而那里该是个数字。新增一个包级测试：任何 flag usage 里出现反引号就失败（本 CLI 每条 usage 描述的都是值，反引号正是把其中一段变成占位符的语法）。

## 0.5.36

- `collider trigger install` 不再覆盖被手改过（或旧版本写入）的触发技能。此前 `trigger status` 说 `stale … install --force`，而 `--force` 这个 flag **根本不存在**——直接 `install` 会把文件换掉，里面属于人的那几行悄悄消失。现在默认拒绝并退出 2，`--force` 才替换；内容一致时仍然是幂等空操作。

## 0.5.35

- `collider rollback` 部分回滚不再退出 0：被手改过的文件依然**原样保留**并逐条打出 `skipped`（这是对的，里面有人的改动），但只要有任何文件没被回滚，退出码就是 2 并说明留下了什么。apply 路径早就以同样的理由拒绝部分成功——「部分成功的 run 报 ok 会让脚本把没写进去当成已经生效」——而 rollback 只执行了这条规则的一半。

## 0.5.34

- `collider doctor` 现在检查**每个托管技能真正的落点**，而不只是目标目录本身。此前目标目录是个普通目录、而目录里 `<name>` 是指向别人包缓存的符号链接时，doctor 报 `ok`，而 `compile.Plan` 对这个技能是 `skip`——诊断回答的是另一个问题。现在对两种按技能建目录的目标端（`claude_code` / `agents_standard`）逐个 Lstat 落点，点名技能、链接目标与 `symlink_policy`。

## 0.5.33

- 「还有多少待编译」原本被算了两遍：`collider status` 数一遍并把用户指向 `apply`，`apply` 自己再数一遍——而且规则不同（一个把 `refuse` 行算进去，一个不算）。今天它们恰好一致，但只要任何一边改变了对某个 plan action 的看法就会分叉，这正是这轮修掉的五个缺陷的共同形状。现在统一走 `compile.PendingDrift`：规则由单测钉住（`refuse` 与 `skip` 都不算待办），并有一个端到端测试**解析 status 打印出来的那个数字**、和 `apply --dry-run` 实际会写的行数比对——比的是用户看到的承诺，不是代码自以为的数字。

## 0.5.32

- `collider export` 不再把编译器会拒绝的技能写出去。此前 `status` 明确标 `invalid`、`apply` 拒绝编译的 `Bad_Name`，`export` 照样写进 rulesync 树并返回 0——它只校验了名字是不是安全的**目录**名。导出的是别人的输入（rulesync，以及读它输出的 harness），把一个规范不接受的文件交出去，等于把一个无法回报的错误递出去。现在导出前走与编译器同一道校验（`compile.ValidateFrontmatter`）：名字不合规范、`description` 缺失或超 1024、`compatibility` 超 500 全部拒绝，提示指向 `collider status`，且不写任何文件。这是「写入路径自带一份更弱的闸门」的第二例（第一例是 `adopt` 绕过 `compatibility`）。

## 0.5.31

- doctor 的同类漏洞已出现四起（技能被静默丢弃、警告重复、redaction/bindings 未加载、账本未解析），所以这一版把它变成**结构约束**：`TestDoctorCoversEveryHomeLoader` 遍历 `cli` 之外的每个包，枚举所有 `func X(home string) (T, error)` 形状的存储加载器，任何一个没有被 doctor 的检查表覆盖就失败。反向验证：临时加一个 `watermark.LoadExtra`，测试立刻点名它。
- 接线时又抓到第五个真缺陷：team manifest **损坏**与**尚未拉取**原本共用一行提示，而那一行说的是较温和的那个——一个被强制的团队配置无法启动的状态，读起来只是「跑一下 team pull 就好」。现在缺失是 warn、损坏是 fail 并点名读不出来的位置。

## 0.5.30

- `collider doctor` 再补一层：账本与状态文件现在**逐个解析**，而不只是检查文件存在。`outcome` 在 `outcomes.jsonl` 损坏时退出 2、`trial status` 在裁决账本损坏时退出 1，而 doctor 在同一个 home 上报 `0 fail`。检查做成表格驱动（`outcomes` / `audit-verdicts` / `audit-violations` / `trial-ledger` / `watermarks` / `decision-ledger` / `project-registry` + 复发记录），坏掉是 `fail` 并点名存储，健康时只打印一行。这是同一形状的第四个缺陷（技能被静默丢弃、警告重复、redaction/bindings 从未加载），所以这一版把清单写成一个可增长的表格，而不是又加一处补丁。

## 0.5.29

- `collider doctor` 补上两个它从来没读过的运行期依赖：`redaction.yaml` 与 `bindings.yaml`。此前在一个 `redaction.yaml` 正则编不过、`bindings.yaml` 已损坏的 home 上，doctor 依然报 `0 fail`——而这两样坏掉都真的会停摆：字典编不过会让所有要脱敏的命令直接失败（加载器自己的原则是「编不过的字典不是少脱敏一点的理由」），bindings 损坏会挡住 `adopt` 记账。现在两者各是一行检查，坏掉是 `fail` 并点名；「没配自定义字典」仍是 `ok`。顺带把 `cli.bindingPath` 与 `paths.BindingsFile` 两份同义路径合成一份。

## 0.5.28

- 文档写明「上游技能自己越界」这条路的答案：实测 `anthropic-skills` 的 `claude-api` 解析后 `description` 1068 字符（规范上限 1024；YAML 折叠标量，按行量不出来），编译会被拒绝、`doctor` 会点名。工具不改写上游字节——剪短上游正文再编译等于本地悄悄发布了与上游不同的副本，下次 `sync` 还会推翻它。所以修复属于上游：订阅修好的版本，或者 `collider adopt` 一份本地副本从此自己维护。两份手册都写清这两条路与理由。

## 0.5.27

- MCP 新增只读工具 `install_health`：返回与 `collider doctor --json` **完全相同**的诊断文档。此前 agent 刚写完规则想问「这台机器健康吗」，只能去 shell 里跑 doctor，而这正是 MCP 端点要避免的往返。诊断逻辑抽成 `collectChecks`，doctor 与 MCP 共用一份——两份实现必然漂移，而 agent 读到的那份恰好是没人修的那份；测试逐条比对两份文档的 checks 与 summary。工具面仍是 5 读 2 写，计数断言同步更新。

## 0.5.26

- `collider doctor --json`：诊断结果现在也是一份可消费的文档 `{home, checks:[{name,status,detail}], summary:{ok,warn,fail}}`。其余每个面都讲 `--json`，只有 doctor 打表格——agent 或调度要问「这台机器健康吗」只能去刮对齐的列，而列宽会随检查名变长而移动。检查失败时文档照常输出、退出码仍是 2：坏掉的那天正是消费者最不该拿到散文的时候。这条用例已登记进 JSON 契约表，而 cobra 审计（`TestEveryCommandWithAJSONFlagHasAContractCase`）现在会自动要求它——加了 flag 忘了用例，构建立刻失败。

## 0.5.25

- `collider doctor` 新增技能文件检查：catalog 加载器遇到解析失败会静默 `continue`，于是一个 frontmatter 坏掉的技能直接从目录里消失，运行结果只报「skill recall returned nothing」——读起来像「没有上游技能」，而不是「有一个技能格式坏了」。doctor 现在逐个读 `canonical/` 与 `cache/bases/` 下的 SKILL.md，把路径、解析错误或越界字段点名报出来（warn，不影响退出码）。真机第一次跑就抓到上游 `anthropic-skills` 的 `claude-api`：description 1068 字符，超过规范 1024 上限——这正是 `apply` 会拒绝编译却从不解释原因的那种。

## 0.5.24

- 原生证据窗口的纯函数补上表驱动测试，顺带修掉两个只有测试才会发现的显示 bug：`trimTo` 按**字节**切，中文规则文本被切在字符中间（`strings.Fields` 先把它变成合法 UTF-8，所以看起来像字体问题）；`compactNumber(999999)` 输出 `1000.0k`，现在会进位成 `1.0M`——没人会手写 1000.0k，读起来就是面板坏了。另外把 `agents_md` 围栏块装不下 `allowed-tools` / `license` / `metadata` / `compatibility` 这件事写进两份手册：那是目标端的形状，不是字段丢了。

## 0.5.23

- frontmatter 校验补齐官方 Agent Skills 规范的其余边界：`compatibility` ≤500 字符、`metadata` 必须是 string → string（`license` / `allowed-tools` 这类规范未定义的字段仍逐字节保留，解析只为校验，不改写产出）。
- 顺带修掉一个只在 `adopt` 路径上出现的洞：`compatibility` 的校验第一版只加在 catalog 加载器上，而 `adopt` / `apply` / 复核屏自己手工构造 `skill.Skill`，于是 501 字符的技能能从 `adopt` 直接编译进目标端——现在统一走 `Skill.WithFrontmatter`，并有测试直接驱动 `adopt` 而不是调用校验函数。
- `metadata` 的值类型错误现在会点名具体键：`frontmatter metadata.tier must be a string (...)`，因为 yaml 自带的 `cannot unmarshal !!int into string` 从不提字段名，作者无从下手。

## 0.5.22

- `collider mcp` 的 `initialize` 不再固定回答 `2024-11-05`：现在按客户端请求的版本协商——实现了就原样回，没实现就回最新实现的，缺省也回最新的。MCP 的 lifecycle 规定服务端回答自己支持的版本、由客户端决定是否继续，固定回答会让要求较新修订版的客户端在第一次工具调用前就断开。支持集合 `{2025-06-18, 2025-03-26, 2024-11-05}` 写在代码里并有测试双向担保：未知的未来版本必须回退而不是握手失败，且 advertised 的每个版本都必须真能回。

## 0.5.21

- 技能名的校验现在只禁止官方 Agent Skills 规范禁止的东西（`agentskills.io/specification`：「Max 64 characters. Lowercase letters, numbers, and hyphens only. Must not start or end with a hyphen.」）。此前的正则额外要求连字符只出现在字母数字段之间，于是上游一个叫 `my--skill` 的技能能正常同步进快照，却在编译时被判「不是 kebab-case」——拒绝了一个规范允许、所有兼容客户端都能加载的名字。错误文案也改成陈述这条规则，而不是自创的 kebab-case 说法；`namePattern` 的双向测试表把规范原句写在上面。

## 0.5.20

- `collider status` 的待编译提示不再附带 `collider adopt`：adopt 会把 skill 的源覆盖回 `canonical/`，而那正是这份漂移的内容——照它做会丢改动。现在只提示 `collider apply`，并加了断言「照着这句话执行后，漂移必须消失」。

## 0.5.19

- `collider status` 一直提示 `N file(s) to compile; run `collider apply``，但照做只会得到 `no reports yet`：canonical 改过之后的待编译没有任何命令能收尾，唯一出口是重新 `adopt`（把 canonical 的改动丢掉）。现在报告为空或干脆没有报告、而 canonical 领先于目标端时，`apply` 会完成这份待编译：一个事务、一个 stamp、可 `rollback`，`--dry-run` 只预览不写入；带 `--filter` / `--only` / `--id` 时不顺带编译——显式选择不该静默放大成整棵树。真机复验：本机 `user-preferences` 的两处 `create` 现在由 `apply --dry-run` 正确预览。

## 0.5.18

- 五处「正常空跑」原来都打成 `ERROR:` 却返回退出码 0（`nothing new`、`nothing to audit after privacy withholding`、`--project` 一条都没剩等）：读 stderr 的人以为失败，看退出码的脚本以为成功。现在零退出码统一走 `NOTE:` 前缀，`ERROR:` 只配非零状态；`exitStatus` 抽成可测函数，五种组合（干净、安静、拒绝、普通失败、包装后的安静结果）都有断言。

## 0.5.17

- MCP 服务「声明的工具」与「能跑的工具」原本是两份列表（`mcpTools()` 的 schema 与 `callTool` 的 switch）：只改一边，agent 拿到的就是第一次调用即报 `unknown tool` 的工具，而构建不吭声。新增 `TestMCPAdvertisedToolsAreExactlyTheDispatchedOnes` 用 AST 读出 switch 的 case 标签与广告列表双向对账；`TestMCPStdioSurfaceKeepsItsProtocolPromises` 按客户端方式驱动 stdio，钉住握手、每个工具的 `inputSchema`（object + `additionalProperties:false`）、未知方法必须 -32601、通知不得有回复、未知工具必须回 error result。两者都做过反向验证。

## 0.5.16

- `--json` 契约测试补上六个此前完全没覆盖的命令：`adopt`、`audit`、`collide`、`contribute`、`projects confirm`、`team pull` 都声明了 `--json`，但契约用例是手写列表，它们一个都没在里面——列表就这样静默烂掉，正是注释里担心的失败。新增的 `TestEveryCommandWithAJSONFlagHasAContractCase` 反过来用 cobra 树枚举真实注册了 `--json` 的命令，任何一个没有用例就失败；用例本身带 `prepare` 钩子（会话、报告、team 仓库、Stage 1/2 stub），复用各命令已有测试的夹具，保证契约用例和行为测试对「一次运行」的理解不会分叉。

## 0.5.15

- `collider doctor` 不再把同一个问题报两次：loopback 上的字面 `api_key` 以前由 config 校验（`gateways.X.api_key`）和 doctor 自己的网关检查（`gateways.X`）各报一次，总结行的 warn 数因此虚高（真机实测 7 → 5）。同一谓词的两份实现合并为 `config.LoopbackURL`，doctor 只保留 config 校验这一处来源，并补上该谓词的真值表测试——它决定字面密钥是 warning 还是 failure，是安全判定，之前只有调用方顺带覆盖（`127.0.0.1.evil.example.com` 之类不算 loopback）。

## 0.5.14

- 隐私谓词「结果即决定」现在有机械门禁：`TestProductionNeverDiscardsAPrivacyDecision` 扫描生产代码，`filterWithheldThreads` / `settleProjects` / `settleCheckpointProjects` / `SendableClusters` 一旦被当作裸语句调用、或把整个返回值赋给空白标识符，构建就失败——这正是 `--from-stage1` 那个漏洞的写法，之前只写在散文约定里，而散文不会让构建失败。lint 本身也有测试（两种丢弃写法都必须被抓到），并在 CONTRIBUTING 里说明新增谓词要登记。

## 0.5.13

- `collider collide --from-stage1 --dry-run` 的估算不再把已扣留的 cluster 算进账单：过滤谓词抽成 `collide.SendableClusters`，恢复路径与 preflight 共用一份，避免两份规则在「人特意锁掉的那条 cluster」上漂移；notes 会写明扣了多少 cluster，因为省掉的费用不解释，会被读成「这轮更便宜」而不是「这轮更安静」。

## 0.5.12

- `collider collide --from-stage1` 的隐私闸门此前是空的：恢复路径先按 checkpoint 的 `project_hint` 结算项目、再把过滤结果丢掉，而引擎自己会重新读一遍 checkpoint，于是已确认 `local` 项目的 cluster 照样进了远端 Stage 2，报告里也没有任何扣留记录。现在扣留决定以 `collide.Options.WithheldProjects` 传给引擎，由引擎在重载时丢弃并披露：报告 `withheld_local_projects` 增加 `clusters` 计数，warning 明确写出扣留了多少 cluster。顺带修掉同路径的第二个缺口——没有 `project_hint` 的 cluster 原先被结算直接跳过，等于在从未被确认的情况下出境；现在它们与线程一致地归入 `(unattributed threads)` 哨兵键，走同一道首检门。

## 0.5.11

- `collider eval` 现在暴露原始 stage 2 提案的可观测性：JSON 报告在每个 case 与每轮 `run_results` 中新增 `proposals` / `destructive_proposals` / `proposal_details`（additive 字段）。proposal 计数来自包装后的 stage 2 原始回复，在 gatekeeper 之前统计；因此一个低置信度的破坏性提案即使只因 `below_confidence_threshold` 被拒（gate 只在没有更早 reason 时才评估破坏性佐证），报告也能看到它是 destructive。destructive 判定复用 gatekeeper 的同一谓词（`collide.IsDestructivePatch`：`delete_block`，或替换后字节变短的 `replace_block`），不另建语义。`rejected_details` 标签同时补上 collision type 与 confidence，格式改为 `skill / type (confidence): reasons`，与 `accepted_details` 一致。pass/fail 与阈值不变。

## 0.5.10

- `collider eval --repeat <n>` 的 JSON 证据不再被最后一轮覆盖：每个 case 的 accepted/rejected 计数与 detail 标签现在聚合所有样本，新增 `run_results` 逐样本保留 accepted/rejected、详情、recall、usage 与是否通过；groundedness 与 patch applicability 也按所有样本计算。连续 0/N 失败不再误标为 `unstable`，`unstable` 只表示不同轮次结果不一致；失败 note 也会指向逐样本证据，而不是把最后一轮误写成全部事实。
- bloat eval 的多线程正例改用互不相同的逐字证据：独立会话不再共享同一句 quote，避免“复制同一句”伪装成跨线程归因；fixture 测试现在强制 positive bloat case 至少跨两条 thread、每条 thread 的 verbatim quote 可区分，且被引用的 thread 必须通过 Stage 0 friction screen，否则 fixed-stage1 下的诚实引用会被门禁结构性误杀。

## 0.5.9

- gatekeeper 现在把 `rule_violated` 单独证据下的删除类补丁机械拒绝为 `removal_needs_harm_evidence:rule_violated`：规则被违反证明的是需要强化，不证明规则有害；这补上 destructive evidence floor 中此前只靠 prompt 复述的一段可机械执行约束。

## 0.5.8

- stage 2 prompt 删除「Zero-Sum Token Budget」复述段：预算仍由结构化 `local_tokens` / `skill_token_budget` 输入与 gatekeeper 的 `over_budget_growth` 机械执行；fixed-stage1 live ablation 在激活预算的 9 个 case-run 中未测得删除前后的行为差异。

## 0.5.7

- `collider eval` 新增 `--max-skill-tokens <n>`：可临时压低 eval 门禁与 stage 2 payload 的每技能 token 预算（0 保持管线默认），用于激活并测量 token-budget prompt 段落的真实作用；JSON 报告同时记录本次生效预算，避免不同实验条件的报告互相混淆。

## 0.5.6

- `collider eval --live` 新增 `--fixed-stage1`：重放 case 自带的 stage 1 extraction、只让后续 stage 走 live 网关。stage 2 prompt ablation 因此不再把 extractor 方差混入结果，negative case 的干扰簇也会确定性地进入被测 stage。

## 0.5.5

- `collider eval --live` 现在与真实碰撞运行共享同一份跨 stage token/成本预算；JSON 报告新增顶层与逐 case `usage`（calls、输入/输出 tokens、成本、retries/repairs、`cost_known`），live prompt ablation 因而可以同时比较质量与实际消耗。

- 参考手册补齐此前遗漏的命令/flag 拼写索引（含 `--home`、eval/audit/patrol/trial/projects 等新增表面），并新增机械测试：Cobra 命令树中的命令与 flag 如果未出现在中英文参考手册、或 README 指向的参考手册锚点失效，测试会直接失败。

## 0.5.4

- 写入可靠性补强：`bindings.yaml` 与项目隐私注册表不再手写 temp/sync/chmod/rename 副本，而是统一走原子写入助手；AST 门禁现在还会拦截生产代码直接使用 `os.CreateTemp` / `os.Rename` 绕过助手。append-only 证据账本仍是明确例外。

- `collider eval` 新增 prompt ablation 入口：`--stage1-prompt <file>` 与 `--stage2-prompt <file>` 可在 `--live` 运行时替换嵌入系统提示词，用于测量某段提示词是否真的影响结果。空文件是合法的“无提示词”对照组。两个 flag 在 mock 模式下会被拒绝（退出码 2），因为 mock 回复本来就不读 system prompt；JSON 报告记录每个覆盖提示词的 SHA-256 与字节数，避免消融实验结果无法回溯。

## 0.5.3

- 写入可靠性修正：状态文件、试用规则文件、UI 偏好、巡逻旋转状态、上游快照、贡献产物与 shadow rulestore 现在都统一经过同一个原子写入助手；新增 AST 级测试门禁，生产代码绕过 `paths.WriteFile` / `WriteSecretFile` 直接使用 `os.WriteFile` 会在测试中失败。仓库根部的过期 `AGENTS.md` 规则已移除，避免 agent 继续复制与实际代码无关的旧锚点约定。

## 0.5.2

- dry-run 成本透明度修正：`collider collide --dry-run` 的分阶段估算新增 `cost_known`。缺少 `pricing_per_1m` 的 remote stage 不再把美元估算显示成 `$0.0000`，而是在文本表中标为 `unknown` 并在 notes 中点名；本地网关与“不会发送任何请求”的运行仍是明确的已知零成本。

## 0.5.1

- 成本透明度修正：碰撞报告新增 `usage.cost_known`。已定价 remote gateway 与本地零成本会明确标记为已知；缺少 `pricing_per_1m` 或 gateway 未返回 metered usage 的 remote 调用不再在终端、Markdown 报告、原生信号面板或 MCP `signal_summary` 中被伪装成 `$0.0000`，而是显示/披露为成本未知，混合窗口只把已定价部分作为下限。

## 0.5.0

- `collider ui` 新增信号面板：近 30 次碰撞报告的成本、tokens、验证碰撞/复发与“值得打断”次数；试用规则生命周期漏斗；最近七个有证据日期的裁决趋势；按违规、复发与证据量排序的技能热点。窗口仍只读证据账本与报告。
- `collider mcp` 新增只读工具 `signal_summary`，让 agent 读取与原生信号面板相同的聚合视图；写工具仍必须有人在控制终端确认。

## 0.4.1

Windows 可移植性修正：

- Windows 加入完整 CI 测试矩阵（含 race）：测试套件修复路径、权限、CRLF 与本地 git remote 的可移植性，Windows 不再只是交叉编译目标。
- 跨机器读取 trace/config 路径时同时识别 POSIX、drive-letter 与 UNC 绝对路径，POSIX 项目键不会在 Windows 上被改写。
- `~` 路径展开不再把 `~name` 误当 home-relative 路径；Windows 本地 bare clone 的 drive-letter 冒号不再被误解析成 scp remote。
- Windows run lock 对无权限打开的存活进程保持保守，不再误当 stale lock；MCP 终端确认增加超时，缺 console 的环境不会永久卡住。

## 0.4.0

规则试用与证据闭环：

- 新增 `collider trial` 生命周期：`classify` / `harvest` / `add` / `adopt` / `status` / `resolve`。additive 规则先进入技能的 trial section，由普通 audit pipeline 测量；autonomy 类规则永不自动采用。
- `trial adopt` 会从线程元数据推断规则归属项目，无法可靠归属的候选保持未匹配或进入全局 user-preferences 通道；verbose memory 会先蒸馏成单行可测量规则，避免审计哈希与试用账本脱节。
- 自动处理阈值保持不对称：带原文证据的 violation 可触发 rollback（且有 72 小时试用期下限），promotion 需要跨至少一周的两轮独立 audit 证据。
- verdict 账本记录线程时间、裁决网关与来源文件；发生在规则采用之前的行为不再能作为 rollback 证据。
- audit extraction 过滤色值、字体、参数表等非 directive reference bullets，减少不可违反的规则造成的噪声与预算浪费。

巡逻与健康检查：

- `patrol --throttle-hours` 支持“每天触发、按周期自省”的调度模式，错过 weekly 时间点后会在下一次触发自动补跑。
- audit rotation 统一覆盖技能与项目，安静目标也会记录 visit，不再永久卡在队首。
- `patrol --health` 增加 instruction-budget 统计与规则重复/合并扫描；`audit --judge` 可为大批量历史扫描指定低成本裁决网关，且账本保留 provenance。

规则版本与溯源：

- 新增私有 shadow-git rulestore：机器造成的规则文件 mutation（trial add/adopt/promote/rollback、collision apply/rollback）都会捕获前后快照与事件；不触碰用户自己的 git 仓库。
- verdicts 现在能回联到提取规则的文件及其版本历史，文本演化与证据时间线可以对照查询。

原生界面与 agent 读接口：

- 新增 `collider ui` 原生 GPU 窗口：总览、试用规则和裁决记录；支持 master-detail 钻取、每规则 verdict 时间线、Obsidian 深底与 Paper 浅底皮肤，偏好只写 `state/ui_prefs.json`。
- `collider apply --gui` 把碰撞复核迁入原生窗口：GUI 与 TUI 使用同一批预渲染 `Item`，只回传 Decision，手写补丁仍会校验 frontmatter 并重算 diff。
- 新增 `collider mcp` stdio MCP server：`patrol_status`、`trial_rules`、`verdicts_query` 只读；`promote_rule` / `rollback_rule` 必须有人在控制终端输入 `yes` 才会写。

预算与隐私配置语义：

- 启用 `max_remote_cost_usd` 的 remote gateway 缺少 `pricing_per_1m` 时，调用现在 fail-closed；`max_remote_cost_usd: 0` 是明确的 token-only 运营模式。
- 空 `privacy_spaces` 明确为合法的单 space 部署，不再作为警告反复打印；项目级 first-seen local/remote 闸门不受影响。

发布工程：

- 源码构建与 CI 使用 Go 1.27.4，覆盖标准库 `net/http` 修复；继续提供 macOS/Linux/Windows 交叉编译产物。

## 0.3.3

隐私语义修正（感谢首轮生产巡逻暴露）：

- **已确认 `local` 的项目在 remote 运行中不再硬中止整场碰撞/审计**。其线程在任何出境之前被扣留：不处理、不记 watermark（之后的本地运行仍能看到），逐项目点名计数披露并写进碰撞报告 `withheld_local_projects`。此前一个 local 项目会让混合隐私需求的用户永远无法跑 remote patrol。同时启用 Homebrew cask 发布（`brew install johnwangggg/tap/memory-collider`）。
- **`collider audit` 补上项目隐私首检门**。审计把线程正文送进裁决网关，此前却不检查新项目确认与 local 锁定——redaction 不是归属。未确认项目现在会中止 remote 审计并点名，与碰撞路径一致。

## 0.3.2

公开发布工程修正（无行为变化）：

- 仓库文档结构调整：详细命令参考、编译契约与不变量清单移入 `docs/reference.zh.md` / `docs/reference.en.md`，README 精简为定位、快速开始与设计原则摘要。
- 内部研究文档不再包含在公开仓库中。

## 0.3.1

首发公开修正版：在 0.3.0 的功能基础上修正发布工程与 CI 可复现性，并处理依赖漏洞。

- `golang.org/x/text` 升级到 v0.39.0，修复 `GO-2026-5970`。
- `.gitattributes` 固定 LF checkout，避免 Windows CI 把 CRLF 转换误判成 gofmt 差异。
- `govulncheck` 升级到 v1.10.0，恢复与当前 Go 工具链兼容。
- Windows CI 明确为交叉编译覆盖；完整测试套件当前在 macOS/Linux 运行，Windows 测试可移植性作为已知缺口公开。

## 0.3.0

从「能跑」到「可信」的一版：补丁必须落得下来、落下来的必须能撤回、发出去的东西必须经过门禁。

### 碰撞与补丁
- **四元碰撞真的成立**：`cache/fetched/` 存最新上游、`cache/bases/` 存上次同步的基线，两处不再互相覆盖；Stage 2 因此能区分「上游新增」与「已在本地被删改」。
- **Stage 2 按 Space 分桶**：每个 Space 独立取数、独立门禁、独立预算，隐私规则锁住的 Space 会让整次运行失败，而不是安静地跳过。
- **补丁原语真正生效**：`patch_ops` 的键与提示词一致（此前每个真实模型回复都被判成空操作），`collider apply` 不再把只带 `patch_ops` 的报告写成 0 字节。
- **保护区**：`<!-- memory-collider:preserve:start -->` 与 `## Local Overrides` 等价；保护区内容逐字节原样保留，无法用子标题或等长替换绕过。
- **引用文档**：`create_file` 可在 `references/` 下新建 `.md`，与正文同一个事务、同一次回滚；已存在的同名文件一律拒绝。`scripts/` 不经补丁，只走编译期审批。
- **复发不改第二次同类规则**：已补过又复发的技能，Stage 2 会收到 `recurred_after_fix`，此时只能改加载时机（`description`/`globs`）或把检查写进 `references/`，否则必须返回空。

### 写入事务
- **一次运行一个 stamp**：canonical 与所有目标的备份落在同一份 `history/<stamp>/manifest.json`，`collider rollback <stamp>` 一次撤干净；按技能回滚恢复最新一份，而不是最老一份。
- **原子写 + 运行锁**：写文件走同目录临时文件 + `fsync` + `rename`；同时第二次 `collider` 会报「另一个运行持有锁」而不是互删对方的备份。
- **两道乐观锁**：报告生成后目标被改会拒（`changed after it was planned`），上次运行后目标被手改也会拒（`edited by hand since collider last wrote it`）。任一目标被拒时退出码为 2。
- **执行位随技能走**：`scripts/*.sh` 到目标端仍是可执行；带可执行文件的技能需要上游显式审批（`security.allow_scripts`）。
- **`--dry-run` 是同一份计划**：预览与实际执行走同一条路径，只是不落盘，输出用 `would write` 而不是 `written`。

### 目标端
- `symlink_policy` 三态真正生效：`skip_with_warning`（默认）、`follow_canonical`（只认指向自己 `canonical/` 的链接）、`copy_detach`（摘掉链接写副本，绝不穿透链接写别人的目录）。拼错是配置错误，不是静默默认。
- 作用域：项目级技能编译到项目目标，`collider collide --project` 只读该目录的轨迹；读不出来的文件是拒绝，不是覆盖。

### CLI 与自动化
- **每条命令一个 JSON 文档**：`--json` 在零结果时也输出 `[]` 而不是 `null`，进度信息走 stderr。
- `collider patrol --dry-run` 不写盘、不请假报告；`collider schedule install` 三平台（launchd / cron / 计划任务）。
- `collider init --force` 永不覆盖手写的 `redaction.yaml`；`collider doctor` 用 `Lstat` 认软链、认 `${VAR}`。
- 复核屏：三种离开方式（保存 / 放弃 / 取消），未复核项记为 `pending` 而不是 `skipped`，`[i]` 的三档忽略写入真账本，`[m]` 真的生效；中文按显示宽度折行并可滚动。

### 安全
- 阻断级上游告警（`pipe_to_shell`、提权）命中即整轮不落盘。
- 脱敏在发出前生效：Space 词典、熵规则、ceiling；没有 redactor 的运行直接报错，不发原始轨迹。
- `contribute --pr` 只发布根因，证据/线程/项目一律拒收而不是清洗，且拒绝在脏工作树上 `reset --hard`。
- 通知：Windows 用 PowerShell 单引号字面量转义（XML 交给解析器），macOS 的 `osascript` 折叠回车。
