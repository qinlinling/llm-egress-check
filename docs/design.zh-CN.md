# LLM 请求出站检查

把模型调用留在本地，在每次合并前检查应用实际构造的请求。首个目标用户是维护客服工单摘要或文本 RAG 的小团队，他们用 OpenAI 兼容 SDK，已有端到端测试，希望检查代码改动有没有把内部字段拼进发往模型的消息。

下载适合系统的 [发布包](https://github.com/qinlinling/llm-egress-check/releases/tag/v0.1.0) 后运行 `llm-egress-check demo`。有 Go 1.23+ 的读者可以在仓库根目录直接运行 `go run ./cmd/llm-egress-check demo`。Windows 和 GitHub Actions 的接入命令见 [README](../README.md)。

## 从问题推导设计

工单摘要需要用户描述和公开工单号。客户的联系方式、内部备注和仅供后台使用的账号标识应留在业务系统。字段筛选可能写在业务层，但消息组装、检索结果拼接和 SDK 序列化都发生在后面。只查模板或只测过滤函数，无法验证最终构造的请求。接收方一旦收到该请求，传输加密也已经完成了它的职责，无法更改接收方能读取的内容。

这个边界有公开证据。OWASP 将检索片段、工具输出等上下文列为敏感信息可能经过的推理阶段表面。OpenAI API 文档说明，默认滥用监控日志可能包含提示词和响应，通常最多保留 30 天。Hermes Agent 社区也有用户报告，在消息组装之后、模型调用之前缺少合适的隐私处理接口。它们支持验证最终请求这一方向，具体的使用成本和接受度要通过试点测量。[OWASP LLM02](https://genai.owasp.org/llm2026/llm022026-sensitive-information-disclosure/) · [OpenAI API 数据控制](https://developers.openai.com/api/docs/guides/your-data) · [Hermes Agent 需求讨论](https://github.com/NousResearch/hermes-agent/issues/57364)

最小的验证需要三项断言。测试请求实际到达接收端，业务所需的合成标记出现，私有字段的合成标记缺席。没有请求时，即使看起来一切干净，检查也应失败。给正向和反向约束配对，才能区分数据最小化、业务字段误删与测试路径没有执行。

## 如何验证

`llm-egress-check demo` 展示合成工单的正常路径和回归路径。正常路径发送摘要所需字段，回归路径把本应留在业务侧的字段拼进消息。两个路径使用本地模拟回复，可以在没有供应商、模型和真实凭据的情况下复现。

`llm-egress-check run --policy POLICY [--timeout 30s] -- COMMAND ...` 给子进程设置本机临时端口的 `OPENAI_BASE_URL` 和测试占位用的 `OPENAI_API_KEY`。应用沿原有 SDK 调用路径发出请求。接收端只接受 `POST /v1/chat/completions` 的严格文本 JSON 子集，检查模型是否在允许列表，按解码后的单个文本字符串匹配区分大小写的禁用字面量，再从通过请求中核对必需的合成标记和最低请求数。通过的请求获得固定 JSON 或 SSE 回复。

任一违规、覆盖不足或子命令失败均会使检查以非零状态退出。工具抑制子进程的标准输出和标准错误，结果用受控诊断说明失败原因，避免请求、匹配值和凭据进入 CI 日志。Go 标准库足以实现该流程，无需外部匹配服务。

检查覆盖指向模拟端点的测试请求。忽略 SDK 环境变量、改用另一个端点或通过其他组件发送的流量在观察范围之外。字面量断言针对已知合成标记，覆盖能力由测试样本和实际执行的路径决定。应用团队应在隔离外网出口的测试任务中运行，测试数据使用合成工单，生产环境仍需自己的数据最小化与出站控制。

## 何时选用

| 需求 | 工具 |
| --- | --- |
| 在 PR 中用合成数据断言指定内容必须或禁止到达测试模型端点，并令失败阻断合并 | `llm-egress-check` |
| 在运行时按策略检查提示和响应，接入 Google Cloud 的敏感数据识别、阻断或遮盖能力 | [Google Cloud Model Armor](https://docs.cloud.google.com/model-armor/overview) |
| 在现有 LiteLLM 代理中做运行时的 PII 屏蔽或拦截 | [LiteLLM Presidio guardrail](https://docs.litellm.ai/docs/proxy/guardrails/pii_masking_v2) |
| 需要多供应商、多端点、流式故障模拟或通用请求记录 | [CopilotKit aimock](https://github.com/CopilotKit/aimock) |

已有通用模拟服务器的团队可以在自身测试框架中添加同样的断言。独立工具的价值在于把出站策略、覆盖检查、退出状态和无正文报告放在一条可复用命令里。

## 验证采用

把 100 个 GitHub stars 作为传播目标。首轮发布以一个可复制的命令、一组正常与回归对照和一份可直接接入的 CI 示例为入口。README 首屏展示一个真实运行结果，GitHub Topics 使用 `llm-security`、`data-loss-prevention`、`ai-testing` 和 `ci`，发布说明邀请维护者带自己的合成测试场景试用。[GitHub Topics](https://docs.github.com/en/repositories/managing-your-repositorys-settings-and-features/customizing-your-repository/classifying-your-repository-with-topics)

首轮邀请 5 个客服助手或 RAG 项目维护者试用，目标是 3 个项目把检查接进自身 CI，接入中位时间低于 10 分钟，并收集至少 2 个可用合成数据公开复现的回归样例。用简短反馈表记录 `跑通示例 → 在自己项目跑通 → 加入 CI` 的转化，GitHub Traffic 的 14 天访客和克隆数据用于判断入口是否有效。[GitHub Traffic](https://docs.github.com/en/repositories/viewing-activity-and-data-for-your-repository/viewing-traffic-to-a-repository)

访问多、试跑少时优先核对 README 的命令和演示。示例跑通、接入失败时优先修复 SDK 配置或缺少的响应形状。外部项目能持续使用，且多个试点遇到同一种兼容问题时，再扩展支持面。用真实接入案例复盘推广效果。
