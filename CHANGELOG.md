# Changelog

用户可见的行为变化。提交历史在 `git log`。

## Unreleased

原生界面与 agent 读接口：

- `collider ui` 增加 Paper 浅底皮肤（蓝 / 橙 accent）与侧边栏换肤入口，偏好只写 `state/ui_prefs.json`；规则详情保留全文，裁决页支持类别与项目过滤，空状态说明来源。
- `collider apply --gui` 把碰撞复核迁入原生窗口：GUI 与 TUI 使用同一批预渲染 `Item`，只回传 Decision，手写补丁仍会校验 frontmatter 并重算 diff。
- 新增 `collider mcp` stdio MCP server：`patrol_status`、`trial_rules`、`verdicts_query` 只读；`promote_rule` / `rollback_rule` 必须有人在控制终端输入 `yes` 才会写。

预算与隐私配置语义：

- 启用 `max_remote_cost_usd` 的 remote gateway 缺少 `pricing_per_1m` 时，调用现在 fail-closed；`max_remote_cost_usd: 0` 是明确的 token-only 运营模式。
- 空 `privacy_spaces` 明确为合法的单 space 部署，不再作为警告反复打印；项目级 first-seen local/remote 闸门不受影响。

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
