# HiAgent 与 AgentScope 技术对比及联调建议

*技术交流稿　　2026 年 12 月 28 日　　HiAgent Core 73956a3*

**HiAgent 将编码任务组织在项目工作区里，AgentScope 提供构建和托管多类智能体的通用框架。** HiAgent 把文件历史、语言服务诊断和会话恢复接入编码流程。AgentScope 也提供编码工具，还能在服务层管理用户、团队成员和执行环境。

建议先让两端独立诊断同一问题。会上优先确定谁调度任务、谁能改动仓库，以及谁有权确认任务完成。

## 以同一会话中的两次请求为例

设想开发者连续提交两条请求。A 要求定位失败用例，B 要求解释修复风险。A 还没结束时，B 的调用方需要等到何时，才能把收到的内容当作自己的答案？

| 讨论对象 | 已有机制 | 对接时要确认的事 |
| --- | --- | --- |
| HiAgent | Go SDK 按请求分别返回结果。远端命令行按会话和运行标识匹配完成事件。 | 谁保存两次请求的关联关系？断线后从哪里查询结果？ |
| AgentScope SDK | [Agent](https://docs.agentscope.io/en/versions/2.0.13/building-blocks/agent/overview) 支持直接返回结果和流式事件。[TeamPipeline](https://docs.agentscope.io/en/versions/2.0.13/release-notes) 可将任务分给多个成员并收回结果。 | 采用一次独立调用，还是让团队成员继续处理同一上下文？ |
| Agent Service | [托管服务](https://docs.agentscope.io/en/versions/2.0.13/deploy/agent-service) 管理用户、会话和事件流。[Agent Team](https://docs.agentscope.io/en/versions/2.0.13/deploy/agent-team) 可创建独立的成员会话并交换消息。 | 成员已回复、主会话已结束和业务验收通过，分别由谁确认？ |

**HiAgent 的排队行为可以复现。** 在 SDK 测试中，先挂起 A，再提交 B。B 保持排队，取消第三条请求不会影响 A 和 B。释放 A 后，两个调用方各自拿到与原请求相符的文本。这个例子说明了请求归属，尚未验证跨服务重试。

> HiAgent 依据　[SDK 排队测试](../pkg/appsdk/queued_run_test.go#L20)、[远端运行确认](../internal/cmd/run.go#L243)、[编辑与诊断](../internal/agent/tools/edit.go#L101)。

### 比较范围

本文采用 [AgentScope Python 2.0.13](https://pypi.org/project/agentscope/2.0.13/) 的公开接口，区分框架与可选的 Agent Service。[AgentScope Runtime](https://runtime.agentscope.io/zh/concept.html) 有独立的 AgentApp 和 Runner。若阿里团队采用 Java 版、Runtime 或内部版本，需要按实际版本重新核对接口。本文未开展同条件的性能或成本对测。

## 哪些机制可以直接对照

| 维度 | HiAgent Core | AgentScope Python 2.0.13 |
| --- | --- | --- |
| 执行循环 | Coordinator 装配模型和工具，SessionAgent 管理回合，Fantasy 驱动模型与工具往返。 | Agent 用[中间件](https://docs.agentscope.io/en/versions/2.0.13/building-blocks/middleware)扩展推理与行动循环，覆盖模型调用、工具执行和压缩。 |
| 文件修改 | 修改已有文件前检查读取记录和修改时间，写入后记录文件历史，并可返回语言服务诊断。 | [内置工具](https://docs.agentscope.io/en/versions/2.0.13/building-blocks/tool/python-tool)也要求先读后改。文件与命令工具可选择本机或沙箱后端。 |
| 任务委派 | Coder 把检索交给默认只读的 Task。后台子任务可查状态、补充指令、切换同一提供商的模型或取消。 | SDK 可并发委派给成员。服务层支持按需创建成员，用模板配置角色与权限，通过成员收件箱通信。 |
| 工具扩展 | Go 工具供主智能体调用。MCP 接入外部工具，Skill 提供操作说明。 | Toolkit 组合 Python 工具、[MCP 客户端](https://docs.agentscope.io/en/versions/2.0.13/building-blocks/tool/mcp)和技能。外部工具可按名单筛选。 |
| 上下文与记忆 | 会话摘要保留近期完整回合。超长工具文本写入文件，模型收到摘录和路径。 | [上下文配置](https://docs.agentscope.io/en/versions/2.0.13/building-blocks/agent/configure-agent)支持压缩及内容外存，还可接入[知识检索和跨会话记忆](https://docs.agentscope.io/zh/versions/2.0.13/others/faq)。 |
| 审批 | 前置 Hook 可拦截或改参。工具按需请求授权。Go SDK 默认跳过审批，宿主可显式开启。 | [权限引擎](https://docs.agentscope.io/en/versions/2.0.13/building-blocks/permission-system/overview)结合规则、运行模式和工具检查，决定允许、拒绝或询问。 |
| 工作区 | Workspace 统一终端操作。文件与命令在执行进程所在环境中运行。 | [工作区管理器](https://docs.agentscope.io/en/versions/2.0.13/deploy/workspace-manager)可按用户、智能体或会话分配资源。本地后端仍使用宿主机。 |
| 身份与托管 | 终端、本地服务和 Go SDK 共用执行逻辑。对外托管时需由宿主校验用户身份和仓库访问权。 | Agent Service 管理多用户资源。默认的 X-User-ID 只传递标识，应用需接入自己的认证系统。 |
| 断线恢复 | 交互客户端重连后重读当前会话。远端批处理在收到完成事件前断流会报错。 | Agent Service 可回放缓冲的会话事件。业务结果保留期需另行约定。 |

**集成时要分清两层责任。** Workspace 在两端分别侧重前端操作和执行环境。MCP 约定工具如何调用，仓库权限、任务归属和重试规则仍需双方商定。

> HiAgent 依据　[工具装配](../internal/agent/coordinator.go#L486)、[子任务](../internal/agent/subagent_tasks.go#L128)、[上下文](../internal/agent/compaction.go#L28)、[SDK 默认审批](../pkg/appsdk/app.go#L103)、[重连](../internal/workspace/client_workspace.go#L582)。

## 先共享只读工具，再决定由谁调度

**首轮让两端独立回答同一问题。** 准备一份固定版本的脱敏示例仓库和一个只读的模型上下文协议（MCP）服务。双方从同一快照读取相同证据，各自返回诊断。这样可以先判断差异来自模型输入、工具结果，还是任务调度。

```mermaid
flowchart TB
    H["HiAgent<br/>Coder 与 MCP 客户端"] -->|只读查询| G["拟建的只读 MCP 服务<br/>校验范围并返回证据"]
    A["AgentScope<br/>Agent 与 Toolkit"] -->|只读查询| G
    G --> R["固定提交的示例仓库与测试日志"]
```

*图 1　首轮联调方案。两端分别调用同一服务，各自保存会话和结果。*

| 方案 | 适用条件 | 新增工作与取舍 |
| --- | --- | --- |
| 共享只读工具 | 验证诊断质量与兼容性。 | 新增适配器，统一查找、读取与证据格式。可以分别运行，不涉及跨端写入。 |
| AgentScope 调用 HiAgent | 需要团队调度与仓库执行分开部署。 | 由外层服务分配任务，适配器用 Go SDK 驱动 HiAgent。需补充鉴权、状态查询、去重和取消。 |
| HiAgent 调用外部服务 | 开发者在终端按需查询知识库或发起专项评审。 | 将 AgentScope 服务封装为受限工具。仅传必要片段，主会话核对建议并申请写入。 |

只读工具可以先约定为 `read_excerpt`，按仓库、提交、文件和行号返回片段及来源。测试时只开放指定快照，关闭绕过该服务的本地文件与命令工具。

### 如果进入跨服务执行阶段

建议每次委派携带 `task_id`、`repo_id`、`base_commit`、允许读取的路径和截止时间。回传状态、证据位置、验证结果、错误类别与用量。服务端校验身份及仓库权限，适配器保存业务任务与内部会话、运行标识的映射。

**建议每个任务只授权一方写入。** 重复请求先查已有记录。若断线时无法确认操作结果，先核对文件差异和执行记录，再决定是否重试。这些接口和去重行为属于联调提案。

> 实现起点　[HiAgent MCP 调用](../internal/agent/tools/mcp-tools.go#L100)、[Go SDK 提交](../pkg/appsdk/app.go#L285)、[运行事件结构](../internal/proto/proto.go#L49)。

## 怎样判断联调值得继续

**先验证模型接口。** AgentScope 提供 [DashScopeChatModel](https://docs.agentscope.io/en/versions/2.0.13/building-blocks/model/llm)。HiAgent 可用 `openai-compat` 试接[阿里云百炼兼容接口](https://help.aliyun.com/zh/model-studio/compatibility-of-openai-with-dashscope)。先验证工具参数、流式分片、调用标识、结果回填与用量字段。本次协议测试使用模拟模型，尚未验证指定千问端点。

两端固定模型快照、推理模式、采样参数、工具清单、仓库提交与预算。尽量使用相同协议。若一端走原生接口，另一端走兼容接口，单独记录协议差异。任务使用独立会话和工作副本，失败样本也保留。

| 建议用例 | 现场操作 | 验收证据 |
| --- | --- | --- |
| 只读定位 | 给出同一条失败日志，要求定位函数、测试与原因。 | 盲审引用的文件和行号，核对结论能否由代码推出。工作树保持不变。 |
| 排队与取消 | 暂停 A，提交 B 和 C，再取消 C，最后释放 A。 | A、B 结果各归其主。C 被确认取消。若目标接口拒绝并发，记录拒绝与排队位置。 |
| 断线与重试 | 在工具返回后、主回复结束前断开客户端，再查询状态。 | 可区分成功、失败、取消和未知。核对重连后有没有重复执行。 |
| 受控改动 | 仅在只读阶段通过后，用独立副本测试拒绝写入、文件被他人修改及一次授权修复。 | 拒绝后无差异，旧版本不被静默覆盖。批准后只改允许文件，目标测试通过。 |

**建议的停止条件。** 一旦发生越权写入、请求与结果错配或重复写入，就暂停写入试点。其余结果按任务通过率、端到端耗时中位数、人工介入次数和每个成功任务的成本比较。成本按全部尝试的总费用除以通过数计算，零通过时只报告总费用。

### 建议在会上确认的三件事

1. 阿里侧使用哪个版本和服务形态？能否固定同一千问模型与工具协议？
2. 哪一方保存任务状态、处理审批和取消？掉线后可以用哪个标识查到结果？
3. 哪个示例仓库可以共享？双方认可哪些测试和文件差异作为通过证据？

> 验证范围　HiAgent 的 7 个 Go 包共 26 项定向测试通过，含[双协议工具往返](../internal/agent/openai_compatibility_test.go#L181)和[回合确认](../internal/server/agent_test.go#L37)。AgentScope 依据公开文档，联调方案尚未执行。
