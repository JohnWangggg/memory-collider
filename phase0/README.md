# Memory Collider Phase 0 认知碰撞评估原型 (Eval Prototype)

本目录用于在实际启动 Go 工程化（Phase 1）前，低成本验证 Memory Collider 最核心的风险点：**防废话静默率、四元碰撞召回率、代码层证据校验、受保护区块零破坏，以及行号无关 `patch_ops` 的补丁可应用率**。

零外部 Python 依赖（仅使用 Python 3.11+ 标准库）。

## 目录结构

- `prompts/`：Stage 1 摩擦提取与 Stage 2 四元三方碰撞的生产级 System Prompts。
- `collider_proto/`：完整 5 级漏斗原型实现：
  - `redactor.py`：L1（密钥/JWT/PEM/DB URI/RFC1918/内网域名/上下文高熵）+ L2（自定义业务词典）脱敏器。
  - `stage0.py`：确定性摩擦启发式预筛 + Claude Code JSONL 会话解析器。
  - `nmem_adapter.py`：Nowledge Mem 真实轨迹适配器（`nmem` CLI，零依赖）。真实会话没有 `tool` 角色，工具调用与报错被压平进 assistant 正文，本模块负责重建工具调用序列、绑定工具输出与调用、从正文里识别真实报错信号。
  - `router.py`：Stage 1.5 双语 BM25 + 技术栈标签 Top-K 技能召回路由器。
  - `patcher.py`：7 种行号无关 `patch_ops` 补丁引擎 + `<!-- memory-collider:preserve -->` 代码级硬保护 + Agent Skills Frontmatter 校验 + 标准 Unified Diff 渲染。
  - `gatekeeper.py`：Stage 2.5 代码门禁（引用原文回溯校验、保护区校验、补丁试应用、置信度与 Top-N 截断、Token 超限告警、上游静态安全扫描）。
  - `llm_client.py`：OpenAI / Anthropic 双协议客户端 + `privacy_spaces` Fail-Closed 硬熔断。
  - `pipeline.py`：Stage 0 → 1 → 1.5 → 2 → 2.5 端到端编排器。
- `evals/`：
  - `skills_catalog.json`：含 Base / Upstream / Local（及受保护区块）的标准化技能评估库。
  - `golden_cases.json`：**50 条黄金评测用例**（20 正样本覆盖 5 类碰撞 + 20 负样本验证防废话 + 10 本地保护对抗样本）。
- `eval_runner.py`：离线 Mock / 真实网关 Live 评测执行器，自动核算 5 项准出红线。
- `test_phase0.py`：确定性核心组件与全链路单元测试套件。

## 快速运行

### 1. 运行单元测试 + 50 例离线全链路自检（无需 API Key / 网络）
```bash
python3 -m unittest discover -s phase0 -p "test_*.py" -v
python3 phase0/eval_runner.py --mode mock
```

### 2. 连接你的真实本地/远程网关跑 Live 黄金评测
```bash
export COLLIDER_STAGE1_PROVIDER=openai_compatible
export COLLIDER_STAGE1_BASE_URL=http://127.0.0.1:8080/v1
export COLLIDER_STAGE1_API_KEY=local
export COLLIDER_STAGE1_MODEL=qwen3-32b-instruct
export COLLIDER_STAGE1_IS_LOCAL=true

export COLLIDER_STAGE2_PROVIDER=anthropic_compatible
export COLLIDER_STAGE2_BASE_URL=https://your-gateway.example.com/v1
export COLLIDER_STAGE2_API_KEY="your-key"
export COLLIDER_STAGE2_MODEL=claude-sonnet-4-5
export COLLIDER_STAGE2_IS_LOCAL=false

python3 phase0/eval_runner.py --mode live --json-out phase0/last_live_eval.json
```

### 3. 用真实 Nowledge Mem 轨迹做试跑（Phase 0 准出必需的「真实轨迹试跑」）

真实轨迹没有 ground truth（没人给真实会话标注"本该产出哪条技能"），所以这一档报告的是**产出率与门禁守约**，而不是 5 项黄金红线：漏斗从真实历史里选中多少摩擦、提取出什么、门禁是否守住（引用零幻觉、补丁零失败）。

```bash
# 只看 Stage 0 漏斗与脱敏/Token 收敛（零 LLM 成本）
python3 phase0/eval_runner.py --mode mock --real --real-threads 20

# 接入网关，对通过漏斗的真实轨迹跑完整 Stage 1/2/2.5
python3 phase0/eval_runner.py --mode live --real --real-threads 20 \
  --json-out phase0/last_real_eval.json

# 只跑某一来源（omp / cursor / alma / AI Now / grok）
python3 phase0/eval_runner.py --mode mock --real --real-threads 50 --real-source omp
```

依赖 `nmem` CLI 在 PATH 上（`nmem threads list --json`）。不可用时返回退出码 2 并打印 `Nowledge Mem adapter unavailable`。

Stage 0 是确定性的、零 LLM 成本，所以它**读整条线程**（不做头部截断：真实长线程的摩擦几乎都在尾部）。只有被选中的线程才需要控制 Stage 1 的输入体积，由 `--real-max-messages`（默认 300）决定**重放窗口**：保留开头 2 条交代意图的消息 + 每条错误消息前后各 3 条的窗口（从最新错误开始），剩余预算用最新的消息从尾部倒着填。原始 `index` 保留，证据引用仍可回溯到源线程。

只有 `--real-stage12-limit`（默认 5）条最高摩擦的线程会进入 Stage 1/2/2.5，避免一次调用塞进几十万 token。报告里的 `By source:` 行给出各来源的选中率——`cursor` 轨迹只记录 `[Tool use: …]` 调用行、不落工具输出，因此结构上不可能产生摩擦信号，这是数据源限制而不是漏斗缺陷。

`Threshold sweep` 行给出各阈值下会入选的线程数，用来按 LLM 预算挑 `--real-min-score`：真实 omp 轨迹里工具报错非常普遍，阈值 1.0 会放进约三分之二的长线程（多为"两条以上工具报错"），阈值 2.0 起才要求连续失败或用户纠正。

### 4. 用真实 Claude Code 会话日志做单会话定向复盘
```bash
# 先零成本查看 Stage 0 摩擦信号与脱敏统计
python3 phase0/eval_runner.py --mode mock --session ~/.claude/projects/<project>/<session>.jsonl

# 接入网关执行完整单会话定向碰撞
python3 phase0/eval_runner.py --mode live --session ~/.claude/projects/<project>/<session>.jsonl
```

### 5. 定向复跑单条 Golden 用例
```bash
python3 phase0/eval_runner.py --mode live --cases pos_03,pos_16,pos_17,pos_18
```
