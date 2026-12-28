# 智能体平台化配置整改与评测演进底座设计

> **状态**：**定稿 v3**（D1–D5 已拍板，见 §7）｜**日期**：2026-12-23
> **实施范围**：本轮实施 Phase 1（§6）；Phase 2 / Phase 3 按路线图另行启动
> **适用仓库**：`WeKnora`
> **关联文档**：[agent-permission-model.md](./agent-permission-model.md)、[15-evaluation.md](../../website-docs/03-features/15-evaluation.md)
> **修订摘要**：见文末 [附录 A：v1 → v2 修订记录](#附录-av1--v2-修订记录)

---

## 0. 背景与整改目标

当前仓库已落地两类极具代表性的业务机器人：
- **知识检索型（`qa_only`）**：面向团队的纯知识库问答助手。
- **工具行动型（`remote_debug`）**：企微群内基于 ONES 工单与 NPC 反向代理隧道的远程只读 SSH 排障专家（协同知识库检索、`ops_preflight_triage`、`ops_readonly_ssh`、`ops_report_kb_conflict`）。

在快速验证阶段，两个机器人的约束、工具注入、默认 Prompt、上下文门禁大多采用 **Case-by-Case 的 `OpsMode / OpsPolicy` 与代码硬编码** 方式实现。随着后续需要：
1. 持续接入多种大模型（云端旗舰 / 轻量 / 私有化开源）与多形态知识库（分块 / FAQ / Wiki / Hybrid）；
2. 横向扩展第 3、第 4 类业务机器人（如工单巡检、售后查单、研发发布辅助等）；
3. 落地「错误分析 → 标尺校准 → 正交归因实验（Stage A/B）→ 帕累托分级路由 → 下一代能力 ROI 闸门」的评测演进飞轮；

现有配置体系已经显露出**字段冗余、跨层耦合、硬编码难动态调整、无法按版本做单变量对照实验**等问题。本文给出针对本仓库的平台化配置整改方案与渐进迁移路径。

**设计取舍原则（v2 新增）**：当前仅有 2 个业务机器人，抽象成本必须由确定收益驱动。因此本方案将「去硬编码 + 可追溯 + Agent 级评测闭环」排在「Profile / CapabilityPack 表化」之前；后者在出现第 3 类机器人或 Agent 变体规模化后再实施。

---

## 1. 现状审计：配置冗余与硬编码全景清单

通过对当前代码库的核查，存在以下 **10 处冗余、双源真相、错层硬编码或隐式耦合**：

| 序号 | 问题类型 | 仓库真实位置 | 具体表现 | 带来的工程痛点 |
| :---: | :--- | :--- | :--- | :--- |
| 1 | **模式字段三层叠床** | `internal/types/custom_agent.go`（`AgentMode` / `AgentType` / `OpsMode`） | 同一个 `CustomAgentConfig` 并存三套模式枚举；其中 `AgentType` 混合了检索形态（`rag-qa` / `wiki-qa` / `hybrid-rag-wiki`）与工具预设（`data-analysis`）两种语义 | 概念重叠，前后端判断分支膨胀（`AgentEditorModal.vue` 中约 40 处 `ops_mode` / `ops_policy` 相关分支） |
| 2 | **工具注册旁路** | `internal/application/service/agent_ops_inspect.go` | `registerOpsInspectTools` 不经过 `tools.EffectiveAllowedTools`，直接按 `OpsPolicy` 布尔开关注册 3 个运维工具 | 工具资产无法统一编排；其他智能体想复用“冲突上报”工具必须挂载 `OpsMode` |
| 3 | **会话模式双源冲突** | `internal/im/types.go`（`IMChannel.SessionMode`）与 `internal/im/service.go:1875-1877`（`GroupSharedSession` 覆盖） | `IMChannel` 已支持 `user / thread / group`，但 ops 策略在群聊中强制覆盖为 `group`，且 **`qa_only` 预设默认同样为 `true`**（`policy.go:83`） | 渠道层会话策略渗入智能体本体，渠道 UI 上显示的会话模式与实际行为不一致 |
| 4 | **IM 写入管控硬编码且语义混叠** | `internal/im/ops_inspect.go`（`isOpsBlockedKBWriteCommand`）与 `internal/im/service.go:2076-2082` | `BlockDirectKBWrite` 同时控制两件事：① 拦截 `/correct`、`/archive`、`/save` 斜杠命令（列表写死在 Go 中）；② **阻止 IM 文件自动入库到渠道知识库** | 渠道写入行为无法按渠道灵活配置；与 Agent 工具权限（`AccessLevel`）是两个不同维度，却挂在 Agent 上 |
| 5 | **Prompt 模板双轨分裂** | `config/prompt_templates/*.yaml` 与 `internal/opsinspect/policy.go`（`DefaultPromptQAOnly` / `DefaultPromptRemoteDebug` / `OpsContextPlaceholder`） | 平台已有 YAML 模板体系（`SystemPromptID`），但双机器人默认模板和 `{{ops_context}}` 写死在 Go 常量中 | 调整默认模板需要改代码重发；评测回归无法定位 Prompt 变化 |
| 6 | **渠道知识库字段语义未显式化** | `internal/im/types.go`（`IMChannel.KnowledgeBaseID`）、`internal/im/service.go:3421`、`internal/im/ops_inspect.go:182-185` | 该字段的真实语义是 **“IM 文件写入目标知识库”**（见 `SetChannelKnowledgeBaseID` 注释与 `channel_kb_scope_test.go`），IM 问答检索范围始终由 Agent 配置决定（`service.go:2062`）。但 ops 门禁又把它复用为 **冲突上报目标 KB**（为空时回退 `agent.KnowledgeBases[0]`） | 不存在 Web / 企微检索口径不一致问题；真正的问题是“写入目标”与“冲突上报目标”复用同一字段且回退规则隐式 |
| 7 | **通用能力开关错挂业务策略** | `session_qa_helpers.go:234`（`RelaxQAGuard`）与 `session_agent_qa.go:187`（无 Rerank 时允许检索） | “放松机械拒答”和“无 Rerank 模型时降级检索”本是通用检索/问答策略，却依赖 `OpsPolicy.RelaxQAGuard` 或 `ResolvePolicy(...).Enabled` 特判 | 普通非运维问答机器人无法直接配置这两项能力 |
| 8 | **执行引擎被 ops 字段隐式改写** | `internal/types/custom_agent.go:708-719`（`IsAgentMode()`） | `OpsMode == "remote_debug"` 或 `EnableReadonlySSH` / `EnableKBConflictReport` 为真时，强制视为 `smart-reasoning` | `AgentMode` 不再是执行引擎的单一真相源；UI 选择 `quick-answer` 但实际跑 ReAct |
| 9 | **运行时上下文渲染依赖 OpsMode 字符串** | `internal/opsinspect/policy.go`（`BuildRuntimeContextBlock` / `EffectiveBotRole`）、`session_qa_helpers.go:315`、`session_agent_qa.go:640` | 是否渲染 NPC 信息与历史命令按 `OpsMode == remote_debug` 判断；`ApplyPromptWithOpsContext` 同时作用于 ReAct System Prompt 与 quick-answer 的 `SummaryConfig.Prompt` | 槽位渲染无法泛化到第 3 类场景 |
| 10 | **运维工具缺少风险分级 + 评测不触达 Agent** | `internal/agent/tools/ops_inspect.go`；`internal/application/service/evaluation.go:133` | ① `ops_*` 工具未声明 `policy.Risk`，`ops_report_kb_conflict`（写入反馈队列）在 `read_only` 档位下的去留无定义；② 现有评测入参为 `datasetID / kbID / chatModelID / rerankModelID`，**不经过 Agent**，结果仅存内存 | 权限模型无法覆盖运维工具；无法对 Agent 的工具 / Prompt / 门禁做可复现评测 |

---

## 2. 目标架构：五层正交配置模型

整改的核心原则是**正交解耦**：按**变化频率、责任主体、复用粒度**将当前扁平字段拆分为 5 个层级，回答“哪些是公共配置、哪些是可复用资产、哪些是智能体私有、哪些属于渠道”。

```mermaid
flowchart TD
    L0["L0 不可变安全内核 (Go 代码红线: sshguard 写黑名单/防注入, 凭据加密脱敏, 工具 Risk 声明)"]
    L1["L1 租户公共基础设施 (模型目录/密钥, 默认 SSH/CIDR/命令白名单, Sandbox/MCP, Prompt 模板库)"]
    L2A["L2-A ModelProfile (主模型 / Thinking / 温度 / 超时, 不可变版本)"]
    L2B["L2-B RetrievalProfile (检索形态 / TopK / 阈值 / Rerank / FAQ / 边界策略, 不可变版本)"]
    L2C["L2-C CapabilityPack (工具组 + 上下文门禁 + ACI 提示片段 + 持久化选项)"]
    L3["L3 独立智能体私有配置 (身份 + 执行引擎 + 引用的 Profile/Pack ID + KB Scope + 业务 Prompt + 输出契约)"]
    L4["L4 渠道与会话接入层 (IMChannel: SessionMode / AllowDM / 渠道写入目标 KB / 文件自动入库 / 禁用斜杠命令)"]

    L0 --> L1
    L1 --> L2A
    L1 --> L2B
    L1 --> L2C
    L2A --> L3
    L2B --> L3
    L2C --> L3
    L3 --> L4
```

> [!NOTE]
> 五层是**目标形态**，不要求一次到位。L2 的表化（`model_profiles` / `retrieval_profiles` / CapabilityPack 注册表）放在 Phase 3 按需实施；Phase 1–2 中 L2 语义先以 **Agent 内联字段 + 通用化命名** 承载。

### 2.1 五层归属判定准则（公共 vs 可复用 vs 私有 vs 渠道）

| 层级 | 责任主体 | 存放内容（对照本仓库） | 为什么必须放在这一层？ |
| :--- | :--- | :--- | :--- |
| **L0 · 不可变安全内核** | 平台研发（代码强制，**永不配置化**） | `sshguard.hardForbiddenCommands`、`forbiddenShellPatterns`、SSH 凭据 AES-GCM 加密与入库/进模型前脱敏、**每个内置工具的 `policy.Risk` 声明** | 安全底线绝不能靠 Prompt 约束，也不能被管理员误关；工具风险等级是 `Decide` 的输入，必须由代码声明 |
| **L1 · 租户公共基础设施** | 租户管理员 | 模型提供商与凭据、`OpsTenantSettings`（默认 SSH 凭据/端口、CIDR 白名单、扩展/禁用只读命令、默认步数上限）、MCP 服务注册表、Sandbox 集群配置、全局 Prompt 模板库 | 密钥轮换、安全边界扩容无需逐个修改智能体（延续现有 `SandboxConfigID` 的间接引用范式） |
| **L2 · 可复用能力 Profile / Pack** | 管理员 / AI 工程师（多智能体按 ID 引用） | ① `ModelProfile`<br/>② `RetrievalProfile`（吸收 `AgentType` 中的检索形态语义）<br/>③ `CapabilityPack`（吸收 `OpsPolicy` 工具/门禁语义与 `AgentType=data-analysis` 的工具预设语义） | 同类机器人共享调优成果；为 Stage A/B 提供可切换的变量单元 |
| **L3 · 智能体私有配置** | 业务负责人 | 名称/头像、执行引擎 `AgentMode`（**唯一真相源**，不再被 ops 字段隐式改写）、引用的 Profile/Pack ID、`KnowledgeBases`（**检索范围唯一真相源**）、`SystemPrompt`、`OutputContract`、执行档位 `AccessLevel`、少量私有 Override | 智能体本体保持极薄、语义清晰 |
| **L4 · 渠道接入层（IMChannel）** | 渠道 / 运维管理员（按群/入口配置） | 平台凭据、`SessionMode`、`AllowDM`、`KnowledgeBaseID`（**渠道文件写入目标 KB**，保留；不再参与冲突上报目标解析）、`AutoIngestFiles`、`BlockedSlashCommands`、入口引导提示语 | 同一个智能体在 Web 端允许单人调试，在企微群要求群共享会话 + 禁私聊 + 禁群内写库——渠道交互约束不应污染智能体大脑 |

> **与 `agent-permission-model.md` 的边界对齐**：
> - **Agent 工具层面**的执行动作是否需要人工确认（`read_only` / `confirm` / `auto_write`）继续由 `internal/agent/policy.Decide(ctx, Action)` 统一裁决；运维工具须补齐 `Risk` 声明后纳入同一裁决链。
> - **渠道入口层面**的写入行为（斜杠命令写库、IM 文件自动入库）不属于 Agent 工具调用，`AccessLevel` 管不到，归 L4 渠道配置。
> - 两者合起来完整替代 `BlockDirectKBWrite`，不再新增平行写权限布尔开关。

### 2.2 `AgentType` 的去向

| 现有 `AgentType` | 目标归属 | 说明 |
| :--- | :--- | :--- |
| `rag-qa` / `wiki-qa` / `hybrid-rag-wiki` | `RetrievalProfile.Strategy` = `chunk_rag` / `wiki` / `hybrid_rag_wiki` | 检索形态语义 |
| `data-analysis` | `CapabilityPack` = `data-analysis` | 工具预设语义（SQL / 统计工具组），不是检索策略 |
| `custom` | 不引用任何预设 Profile / Pack | 全手工配置 |

`AgentType` 在迁移期作为**创建时的预设填充入口**保留（只影响新建时的默认值），运行时不再读取。

---

## 3. 核心数据结构草案与字段迁移映射

### 3.1 Override 语义约束（v2 新增，适用于所有 Profile 覆写）

现有 `CustomAgentConfig` 中大量字段为非指针值类型（如 `FAQPriorityEnabled bool`、`Temperature float64`、`EmbeddingTopK int`），**无法区分“未设置”与“显式设为零值”**。凡参与“Profile + 私有 Override”合并的字段，必须满足以下之一：

1. Override 结构体使用指针类型（`*bool` / `*float64` / `*int`），`nil` 表示继承 Profile；
2. 或使用显式字段掩码 `OverriddenFields []string`。

本设计采用方案 1。合并函数集中在单一 `ResolveEffectiveConfig(agent, profiles) EffectiveConfig` 中，禁止在调用点各自合并。

### 3.2 目标核心模型草案（Go Struct / JSON 语义）

#### L2-A：`ModelProfile`（不可变版本）
```go
// model_profiles 只保存“当前指针”，内容存于 model_profile_revisions（只追加，不允许 UPDATE）。
type ModelProfile struct {
    ID              string `json:"id"`
    TenantID        uint64 `json:"tenant_id"`
    Name            string `json:"name"`
    CurrentRevision int    `json:"current_revision"`
}

type ModelProfileRevision struct {
    ProfileID           string              `json:"profile_id"`
    Revision            int                 `json:"revision"`     // 只追加
    ContentSHA256       string              `json:"content_sha256"`
    PrimaryModelID      string              `json:"primary_model_id"`
    QueryModelID        string              `json:"query_model_id,omitempty"` // 替代 QueryUnderstandModelID
    Temperature         float64             `json:"temperature"`
    MaxCompletionTokens int                 `json:"max_completion_tokens"`
    ReasoningEffort     string              `json:"reasoning_effort,omitempty"` // 对齐 internal/models/api.ReasoningEffort
    LLMCallTimeoutSec   int                 `json:"llm_call_timeout_sec,omitempty"`
    RoutingPolicy       *ModelRoutingPolicy `json:"routing_policy,omitempty"` // 仅预留，见 D3
}

type ModelRoutingPolicy struct {
    Enabled           bool     `json:"enabled"`
    EscalationModelID string   `json:"escalation_model_id"`
    EscalationEffort  string   `json:"escalation_effort,omitempty"`
    TriggerConditions []string `json:"trigger_conditions,omitempty"` // 触发器实现待 Stage B 数据后定稿
}
```

#### L2-B：`RetrievalProfile`（不可变版本，结构同上：指针表 + 只追加 revision 表）
```go
type RetrievalProfileRevision struct {
    ProfileID                string  `json:"profile_id"`
    Revision                 int     `json:"revision"`
    ContentSHA256            string  `json:"content_sha256"`
    Strategy                 string  `json:"strategy"` // "chunk_rag" | "wiki" | "hybrid_rag_wiki"（吸收 AgentType 检索语义）
    RerankModelID            string  `json:"rerank_model_id,omitempty"`
    AllowSearchWithoutRerank bool    `json:"allow_search_without_rerank"` // 取代 session_agent_qa.go:187 的 ops 特判
    EmbeddingTopK            int     `json:"embedding_top_k"`
    KeywordThreshold         float64 `json:"keyword_threshold"`
    VectorThreshold          float64 `json:"vector_threshold"`
    RerankTopK               int     `json:"rerank_top_k"`
    RerankThreshold          float64 `json:"rerank_threshold"`
    FAQPriorityEnabled       bool    `json:"faq_priority_enabled"`
    FAQDirectAnswerThreshold float64 `json:"faq_direct_answer_threshold"`
    FAQScoreBoost            float64 `json:"faq_score_boost"`
    EnableQueryExpansion     bool    `json:"enable_query_expansion"`
    EnableRewrite            bool    `json:"enable_rewrite"`
    BoundaryStrategy         string  `json:"boundary_strategy"` // "strict_refuse" | "helpful_clues" | "open_fallback"；取代 RelaxQAGuard
    FallbackStrategy         string  `json:"fallback_strategy"` // "fixed" | "model"
    FallbackResponse         string  `json:"fallback_response,omitempty"`
    CitationEnabled          bool    `json:"citation_enabled"`
}
```

> [!IMPORTANT]
> `RetrievalProfile` **不包含知识库选择**。分块 / FAQ / Wiki 是知识库自身的能力属性（`kb.Capabilities()`），横评知识库必须切换 L3 的 `KnowledgeBases`，而不是切换检索参数。

#### L2-C：`CapabilityPack`（取代硬编码 `OpsMode / OpsPolicy` 的通用能力包）
```go
// CapabilityPack 将“一组工具 + 前置上下文门禁 + 专属 ACI 提示词 + 持久化行为”打包为可复用的能力单元。
// 关键约束：Pack 内依赖门禁上下文的工具，只有在门禁产出上下文后才会被注册（见 3.5）。
type CapabilityPack struct {
    ID                  string           `json:"id"` // 例: "ops-readonly-ssh", "kb-conflict-feedback", "data-analysis"
    Name                string           `json:"name"`
    Tools               []string         `json:"tools"`                  // 统一走 ToolRegistry
    RequiresContext     bool             `json:"requires_context"`       // 工具依赖 ContextGate 产出的 TurnContext
    ACIPromptTemplateID string           `json:"aci_prompt_template_id"` // 自动注入的工具安全/收敛规范片段
    ContextGate         *ContextGateSpec `json:"context_gate,omitempty"` // 声明式输入门禁（取代 RequireONES*/RequireNPC*）
    WorkspacePersist    bool             `json:"workspace_persist"`      // 取代 PersistWorkspace
    ForcesReAct         bool             `json:"forces_react"`           // 显式声明需 smart-reasoning；取代 IsAgentMode() 隐式改写
}

type ContextGateSpec struct {
    ExtractorID          string   `json:"extractor_id"`   // 可插拔解析器 ID，如 "ones_npc_parser"
    RequiredSlots        []string `json:"required_slots"` // 例: ["project", "ticket_no", "npc_endpoint"]
    RenderSlots          []string `json:"render_slots"`   // 渲染进 Prompt 的槽位；取代 BuildRuntimeContextBlock 中的 OpsMode 判断
    SwitchMode           string   `json:"switch_mode"`    // "auto" | "manual_reset"（取代 TicketSwitchMode）
    MissingSlotsTemplate string   `json:"missing_slots_template,omitempty"`
    SwitchNoticeTemplate string   `json:"switch_notice_template,omitempty"`
}
```

> `ForcesReAct` 只做**校验**而非隐式改写：保存 Agent 时若引用了 `ForcesReAct=true` 的 Pack 但 `AgentMode=quick-answer`，接口返回校验错误，由用户显式选择执行引擎。

#### L3：瘦身后的 `CustomAgentConfig`（私有装配层）
```go
type AgentConfigV2 struct {
    // 1. 执行引擎与权限档位（AgentMode 为执行引擎唯一真相源）
    AgentMode   string               `json:"agent_mode"` // "quick-answer" | "smart-reasoning"
    AccessLevel AssistantAccessLevel `json:"access_level,omitempty"`

    // 2. 引用的公共 Profile 与能力包
    ModelProfileID     string   `json:"model_profile_id,omitempty"`
    RetrievalProfileID string   `json:"retrieval_profile_id,omitempty"`
    CapabilityPackIDs  []string `json:"capability_pack_ids,omitempty"`
    AllowedTools       []string `json:"allowed_tools,omitempty"` // 保留现有语义：显式工具白名单

    // 3. 私有知识域与资源引用（KnowledgeBases 为检索范围唯一真相源）
    KBSelectionMode     string   `json:"kb_selection_mode"`
    KnowledgeBases      []string `json:"knowledge_bases,omitempty"`
    MCPSelectionMode    string   `json:"mcp_selection_mode,omitempty"`
    MCPServices         []string `json:"mcp_services,omitempty"`
    SkillsSelectionMode string   `json:"skills_selection_mode,omitempty"`
    SelectedSkills      []string `json:"selected_skills,omitempty"`
    SandboxConfigID     string   `json:"sandbox_config_id,omitempty"`

    // 4. 私有行为 Prompt 与输出契约
    SystemPromptID   string `json:"system_prompt_id,omitempty"` // 指向 YAML 模板（随 git 版本化）
    SystemPrompt     string `json:"system_prompt,omitempty"`    // 私有覆写内容
    OutputContractID string `json:"output_contract_id,omitempty"`

    // 5. 实例级覆写：一律指针，nil = 继承 Profile（见 3.1）
    ModelOverride       *ModelOverride     `json:"model_override,omitempty"`
    RetrievalOverride   *RetrievalOverride `json:"retrieval_override,omitempty"`
    MaxIterations       *int               `json:"max_iterations,omitempty"`
    MemoryEnabled       *bool              `json:"memory_enabled,omitempty"`
    ContextGateOverride *ContextGateSpec   `json:"context_gate_override,omitempty"`
}
```

> v1 中的 `SystemPromptRev int` 已删除：YAML 模板由 git 版本化，DB 中的私有 Prompt 无天然版本号，二者混用整数版本没有意义。追溯统一依赖 `EffectiveConfigSnapshot.prompt_sha256`（见 §5）。

#### L4：扩展后的 `IMChannel`（渠道接入层）
```go
// 以增量列的形式加在 im_channels 上；已有字段保持原语义。
type IMChannel struct {
    // ... 现有字段 ...
    KnowledgeBaseID string `json:"knowledge_base_id"` // 保留：渠道写入目标 KB（IM 文件入库 / 冲突上报默认目标）
    SessionMode     string `json:"session_mode"`      // 保留：user | thread | group，成为会话模式唯一真相源

    // 新增：
    AllowDM              *bool    `json:"allow_dm,omitempty"`              // 取代 OpsPolicy.BlockIMDM（取反）；nil = 兼容回退
    DMBlockedMessage     string   `json:"dm_blocked_message,omitempty"`
    AutoIngestFiles      *bool    `json:"auto_ingest_files,omitempty"`     // 取代 BlockDirectKBWrite 中的“文件自动入库”分支；nil = 兼容回退
    BlockedSlashCommands []string `json:"blocked_slash_commands,omitempty"` // 取代硬编码 /correct, /archive, /save
    BlockedCommandReply  string   `json:"blocked_command_reply,omitempty"`
}
```

> 迁移期 `AllowDM` / `AutoIngestFiles` 使用指针：`nil` 表示“渠道未显式配置”，此时回退读取所绑定 Agent 的旧 `OpsPolicy`，保证行为不变。

### 3.3 现有 `OpsPolicy` 全部 14 个字段迁移去向表

| 现有字段（`OpsPolicy`） | 目标归属层级 | 目标字段 / 机制 | 迁移说明 |
| :--- | :--- | :--- | :--- |
| `BlockIMDM` | **L4 渠道层** | `IMChannel.AllowDM`（取反） | 属于 IM 入口管控 |
| `DMBlockedMessage` | **L4 渠道层** | `IMChannel.DMBlockedMessage` | 同上 |
| `GroupSharedSession` | **L4 渠道层** | `IMChannel.SessionMode = "group"` | 消除与 `SessionMode` 的双源；**注意 `qa_only` 预设默认也为 `true`**，回填规则见 3.4 |
| `BlockDirectKBWrite` | **L4 渠道层（两个字段）** | `IMChannel.BlockedSlashCommands = ["/correct","/archive","/save"]` + `IMChannel.AutoIngestFiles = false` | 两个分支分别迁移；**不映射到 `AccessLevel`**（`AccessLevel` 只管 Agent 工具调用，管不到斜杠命令与文件入库） |
| `RequireONESProject` | **L2-C 能力包** | `ContextGateSpec.RequiredSlots` (`"project"`) | 泛化为声明式槽位 |
| `RequireONESTicket` | **L2-C 能力包** | `ContextGateSpec.RequiredSlots` (`"ticket_no"`) | 同上 |
| `RequireNPCEndpoint` | **L2-C 能力包** | `ContextGateSpec.RequiredSlots` (`"npc_endpoint"`) | 同上 |
| `MissingContextHint` | **L2-C 能力包 / L3 覆写** | `ContextGateSpec.MissingSlotsTemplate` | 同上 |
| `TicketSwitchMode` | **L2-C 能力包** | `ContextGateSpec.SwitchMode` | 泛化为任意会话上下文切换策略 |
| `TicketSwitchMessage` | **L2-C 能力包 / L3 覆写** | `ContextGateSpec.SwitchNoticeTemplate` | 同上 |
| `PersistWorkspace` | **L2-C 能力包** | `CapabilityPack.WorkspacePersist` | 跟随排障能力包启用 |
| `EnableReadonlySSH` | **L2-C 能力包** | `CapabilityPackIDs` 包含 `"ops-readonly-ssh"` | 与 `ContextGate` **同步迁移**（工具运行时依赖门禁产出的 `TurnContext`） |
| `EnableKBConflictReport` | **L2-C 能力包** | `CapabilityPackIDs` 包含 `"kb-conflict-feedback"` | 冲突上报目标 KB **固定为 Agent 唯一绑定的知识库**（D2：启用冲突上报的 Agent 必须且只能绑定 1 个 KB，见 §3.9）；不再读取渠道 KB，也不接受模型传入的 KB 参数 |
| `RelaxQAGuard` | **L2-B 检索 Profile** | `BoundaryStrategy = "helpful_clues"` | 回归为通用 QA 边界策略 |

### 3.4 渠道回填规则（v2 新增，保障零行为变化）

Agent 与 IMChannel 是**一对多**关系，策略从 Agent 迁到渠道需要显式回填：

1. **回填对象**：所有绑定了 `ResolvePolicy(agent).Enabled == true` 的 Agent 的 IMChannel。当前运维机器人**仅基于企业微信实现**（D4），企微不支持 `thread` 模式（前端强制 `user`），因此回填只涉及 `user → group`。
2. **回填内容**（按该 Agent 当前 **resolved** 策略，而非原始 override）：
   - `GroupSharedSession == true` 且 `channel.SessionMode == "user"` → 改写为 `"group"`；若意外遇到非企微平台或 `thread` 模式的渠道，回填脚本跳过该渠道并输出告警，不做改写；
   - `BlockIMDM` → `AllowDM = !BlockIMDM`；`DMBlockedMessage` 原样复制；
   - `BlockDirectKBWrite == true` → `BlockedSlashCommands = ["/correct","/archive","/save"]`，`AutoIngestFiles = false`；否则 `AutoIngestFiles = true`、`BlockedSlashCommands = []`。
3. **回填时机**：作为 `migrations/custom/versioned/` 与 `migrations/custom/sqlite/` 中的一次性数据迁移执行；迁移前输出受影响渠道清单（dry-run）。
4. **迁移后行为**：渠道字段为单一真相源；之后修改 Agent 的 `OpsMode` 预设**不再联动**渠道配置，前端在 Agent 编辑页提示“渠道交互规则请在渠道设置中修改”。
5. **兼容窗口**：在旧字段被删除前，读取路径保持 `渠道显式值 > Agent 旧 OpsPolicy 回退`。

### 3.5 工具注册前提（v2 新增）

运维工具统一进入 `ToolRegistry` 注册链后，仍需满足**能力前提过滤**（与 `registerTools` 中“无 KB 不注册检索工具”的既有原则一致）：

| 工具 | 注册前提 |
| :--- | :--- |
| `ops_preflight_triage` / `ops_readonly_ssh` | `opsInspectService != nil` **且** `opsinspect.TurnContextFromContext(ctx) != nil`（即本轮已通过门禁并绑定 NPC 入口） |
| `ops_report_kb_conflict` | `opsInspectService != nil` 且 Agent **恰好绑定 1 个知识库**（§3.9） |

不满足前提时静默不注册并打日志，避免 Web 端或未过门禁时 LLM 调用必然失败的工具。

### 3.6 运维工具风险分级（v2 新增）

| 工具 | `policy.Risk` | `read_only` 档位下 |
| :--- | :--- | :--- |
| `ops_preflight_triage` | `RiskProbe`（连接外部系统但不改数据） | 保留 |
| `ops_readonly_ssh` | `RiskProbe`（外部只读，sshguard 强制） | 保留 |
| `ops_report_kb_conflict` | `RiskProbe`（D5：只写入 `answer_feedback` 待审队列，**禁止直接写知识库**；IM 无审批交互，故不走 Ask） | 保留 |

> 代码注释须说明将冲突上报归为 `RiskProbe` 的理由：它只产生一条待审核记录，不触达任何知识库内容；知识库变更必须经管理员在「知识演进」工作台中草稿 → 回归 → 发布。`remote_debug` 机器人的 `AccessLevel` 设为 `read_only`（D5 选项 A），从而同时移除 MCP 写工具与 Wiki 写工具。

### 3.7 整改后的两个机器人配置对比

| 配置项 | `qa_only`（团队知识库问答机器人） | `remote_debug`（NPC 远程只读排障机器人） |
| :--- | :--- | :--- |
| `AccessLevel` | 不变（默认 `auto_write`） | `read_only` |
| `KnowledgeBases` | 不限 | **恰好 1 个**（亦为冲突上报目标） |
| `AgentMode` | `quick-answer`（或 `smart-reasoning`） | `smart-reasoning`（Pack 声明 `ForcesReAct`，保存时校验） |
| 模型配置 | Phase 1–2：内联字段；Phase 3：`mp-fast-qa` | Phase 1–2：内联字段；Phase 3：`mp-ops` |
| 检索配置 | `BoundaryStrategy: helpful_clues` | `AllowSearchWithoutRerank: true`，`BoundaryStrategy: strict_refuse` |
| `CapabilityPackIDs` | `[]`（零运维耦合） | `["ops-readonly-ssh", "kb-conflict-feedback"]` |
| `SystemPromptID` | `ops_qa_only`（YAML 模板库） | `ops_remote_debug`（YAML 模板库） |
| `OutputContractID` | 空 | `ops_two_stage_report` |
| 企微渠道配置 | `AllowDM: true, SessionMode: "group"`（**与现网 `qa_only` 默认行为保持一致**）, `AutoIngestFiles: true` | `AllowDM: false, SessionMode: "group", AutoIngestFiles: false, BlockedSlashCommands: ["/correct","/archive","/save"]` |
| 渠道 `KnowledgeBaseID` | 文件入库目标 KB（可空） | 不使用（`AutoIngestFiles=false`；冲突上报目标为 Agent 唯一 KB） |

### 3.8 冲突上报准确性留存（D5 新增，用于后续考核）

冲突上报不再需要审批即可提交，但**每一条上报是否准确必须由管理员判定并留存**，作为后续对机器人（及其配置版本）的考核数据。

**数据结构**（`answer_feedback` 增量加列，迁移放入 `migrations/custom/versioned/` 与 `migrations/custom/sqlite/`）：

| 列 | 类型 | 说明 |
| :--- | :--- | :--- |
| `review_verdict` | `varchar(20)`，默认 `''` | `accurate` / `inaccurate`；`''` 表示尚未判定 |
| `verdict_note` | `text` | 判定理由（判定为 `inaccurate` 时必填） |
| `verdict_by` | `varchar(64)` | 判定人 UserID |
| `verdict_at` | `timestamp`，可空 | 判定时间 |
| `config_sha256` | `varchar(64)`，默认 `''` | 上报当轮的 `EffectiveConfigSnapshot.config_sha256`，用于按配置版本统计准确率 |

**规则**：
1. `source = 'ops_conflict'` 的反馈在被关闭（`ignore` / `acknowledge` / `correct` / 发布修订）时，**必须先给出 `review_verdict`**，否则接口返回 400。其他来源的反馈不强制。
2. 判定可在关闭前单独提交（新增 `PUT /api/v1/answer-feedback/:id/verdict`），也可随审核动作一并提交（`Review` 请求体新增 `verdict` / `verdict_note` 字段）。判定写入后允许修改，修改时更新 `verdict_by` / `verdict_at` 并写审计日志。
3. 冲突上报工具本身**只插入 `answer_feedback` 记录**，不调用任何知识写入接口；补充单测断言 `ReportKBConflict` 不产生 `knowledges` / `chunks` 写入。
4. 统计接口 `GET /api/v1/answer-feedback/ops-conflict/stats?agent_id=&from=&to=`：返回 `total` / `accurate` / `inaccurate` / `pending` 计数、准确率（`accurate / (accurate + inaccurate)`），并支持按 `config_sha256` 分组。
5. 前端 `AnswerFeedbackDetail.vue`：`ops_conflict` 来源显示「上报准确 / 上报不准确」判定控件与理由输入框；列表页支持按判定状态筛选。

### 3.9 冲突上报 Agent 的知识库约束（D2）

为防止信息错乱，**启用冲突上报（`EnableKBConflictReport` 或 `remote_debug` 预设）的 Agent 必须且只能绑定 1 个知识库**，该知识库即冲突上报目标与最终修订入库的默认目标。

1. **保存时校验**：创建 / 更新 Agent 时，若启用冲突上报且 `KBSelectionMode != "selected"` 或 `len(KnowledgeBases) != 1`，返回校验错误。
2. **存量数据**：Phase 1 迁移以 dry-run 输出不满足约束的 Agent 清单；运行期对不满足约束的存量 Agent 不注册 `ops_report_kb_conflict` 并打告警日志（不自动改写其 KB 配置）。
3. **上报取值**：`ReportKBConflict` 的目标 KB 固定取 `agent.KnowledgeBases[0]`；删除 `KBConflictInput.KnowledgeBaseID` 的覆写能力（或忽略并记日志），工具 Schema 中同步移除该参数。
4. **审核预填**：`AnswerFeedbackDetail.vue` 预填顺序改为 `proposal.kb → feedback.kb → 空`，**删除按名称 `'XBROTHER'` 兜底的硬编码**。

---

## 4. Prompt 分层拼装与去硬编码设计

消灭 [policy.go](file:///d:/gopath/WeKnora/internal/opsinspect/policy.go#L20-L46) 中硬编码大段字符串，并让 Prompt 改动可被评测系统精准追踪：

```mermaid
flowchart LR
    P1["Layer 1: CapabilityPack ACI 片段 (只读约束/工具调用规范, 自动注入)"] --> M["Prompt Assembler"]
    P2["Layer 2: Role & Task Prompt (config/prompt_templates/*.yaml + 智能体私有编辑)"] --> M
    P3["Layer 3: OutputContract (结构化输出契约, 同步复用于评测格式断言)"] --> M
    P4["Layer 4: Runtime Context Slots (通用 context.* 槽位注入, 兼容 ops_context 别名)"] --> M
    M --> Final["最终 Prompt + prompt_sha256"]
```

**直接收益**：
1. 业务人员修改 Layer 2（人设/风格）时，不会意外删掉 Layer 1（只读红线与工具调用约束）；
2. Layer 3（输出契约）同时作为运行期约束与评测期结构校验的单一真相源；
3. `DefaultPromptQAOnly` 与 `DefaultPromptRemoteDebug` 迁入 `config/prompt_templates/`（新增 `ops_prompts.yaml`），与系统其他模板走同一加载与 i18n 管线；版本追溯依赖 git + `prompt_sha256`。

**适用范围**：拼装器需同时覆盖 ReAct 的 `agentConfig.SystemPrompt`（`session_agent_qa.go:640`）与 quick-answer 的 `SummaryConfig.Prompt`（`session_qa_helpers.go:315`），两条路径共用同一函数，避免再次分裂。

---

## 5. 原生对接“评测与 ROI 演进飞轮”的工程接口

1. **配置快照（`EffectiveConfigSnapshot`）——存完整内容，而非仅存版本号**：
   - 每次会话轮次在进入模型前，由 `ResolveEffectiveConfig` 计算**完整生效配置**，序列化为规范化 JSON 并计算 `config_sha256`：
     ```json
     {
       "agent_id": "...",
       "config_sha256": "9f2e...",
       "prompt_sha256": "a1b2...",
       "refs": {
         "model_profile": "mp-ops@3",
         "retrieval_profile": "rp-hybrid@2",
         "capability_packs": ["ops-readonly-ssh", "kb-conflict-feedback"]
       },
       "effective": { "model": { "...": "..." }, "retrieval": { "...": "..." }, "tools": ["..."], "kb_ids": ["..."] }
     }
     ```
   - 完整 `effective` 内容按 `config_sha256` 内容寻址去重存储（同一配置只存一份）；Langfuse metadata（`internal/tracing/langfuse/`）与 `incident.json` 只写哈希与 `refs`。
   - 这样即使 Phase 1–2 尚无 Profile 表，或 Profile 被误改，Bad Case 仍能 100% 还原当时配置。
2. **Agent 级评测执行器（v2 新增，Phase 2 核心）**：
   - 现有 `EvaluationService.Evaluation` 以 `kbID / chatModelID / rerankModelID` 为入参，绕过 Agent，只能评测“检索 + 生成”管线；它继续保留用于纯 RAG 横评。
   - 新增 `AgentEvalRunner`：输入 `agent_id + dataset_id + overrides`，复用真实 Agent 运行链路（工具注册、Prompt 拼装、门禁），输出逐条结果 + `EffectiveConfigSnapshot`。
   - 结果持久化到新表（取代内存 `evaluationMemoryStorage` 的临时存储），关联 `config_sha256`。
3. **评测态正交覆盖入口（Evaluation Override Hook，仅 Admin / Eval Key 可用）**：
   - `override_kb_ids` → **Stage A（固定模型横评知识库）**；
   - `override_retrieval` / `override_retrieval_profile_id` → 固定知识库横评检索参数；
   - `override_model` / `override_model_profile_id` → **Stage B（固定知识库横评模型）**；
   - `override_oracle_contexts` → **Phase 0（跳过检索/采集测生成上界）**。
   - Phase 1–2 中 override 直接作用于内联字段；Phase 3 后同时支持 Profile ID。
4. **工具执行器依赖注入（支撑 `remote_debug` 离线工单回放）**：
   ```go
   type RemoteCommandExecutor interface {
       RunPreflight(ctx context.Context, target TargetSpec) (PreflightSnapshot, error)
       RunReadOnlyCommand(ctx context.Context, target TargetSpec, cmd string, opts ExecOpts) (CommandResult, error)
   }
   ```
   - **生产环境**注入 `LiveSSHExecutor`；**离线评测/CI 回归**注入 `RecordedReplayExecutor`（加载脱敏工单 Fixture，**`sshguard` 校验强制在 Executor 之前执行**）；参照 `internal/application/service/memory/eval_test.go` 的双模式 Harness 跑 `k = 3` 次 `pass@3` 与 `pass^3`。

---

## 6. 三阶段渐进式整改路线图（兼容迁移）

严禁一次性推倒重写。分 3 个独立可交付阶段推进，每阶段保持老数据兼容、现网行为不变。

```mermaid
flowchart LR
    P1["Phase 1: 去硬编码 + 渠道收口 + 快照"] --> P2["Phase 2: Agent 级评测执行器 + 离线回放"]
    P2 --> P3["Phase 3 (按需): Profile/Pack 表化 + ContextGate 泛化"]
```

### Phase 1：去硬编码、消冗余、可追溯（1–2 周 · 仅增量加列，不删改现有列）
- **核心改动**：
  1. 将 `DefaultPromptQAOnly` / `DefaultPromptRemoteDebug` 迁入 `config/prompt_templates/ops_prompts.yaml`，`policy.go` 改为读模板注册表；抽出统一 Prompt 拼装函数，同时覆盖 ReAct 与 quick-answer 两条路径。
  2. `im_channels` 增量加列 `allow_dm`、`dm_blocked_message`、`auto_ingest_files`、`blocked_slash_commands`、`blocked_command_reply`（迁移放入 `migrations/custom/versioned/` 与 `migrations/custom/sqlite/`）；按 §3.4 回填；读取路径为“渠道显式值 > Agent 旧 OpsPolicy 回退”；`service.go:1875-1877` 的会话模式覆盖改为只读渠道 `SessionMode`（回填后行为等价）。
  3. 补充 `IMChannel.KnowledgeBaseID` 的字段注释与 UI 文案为“渠道文件写入目标知识库”；按 §3.9 实施冲突上报 Agent 的单 KB 约束（保存校验 + 上报目标固定为 Agent 唯一 KB + 删除 `XBROTHER` 前端硬编码）。
  4. 新增通用字段 `AllowSearchWithoutRerank`、`BoundaryStrategy`（内联在 `CustomAgentConfig`），替换 `session_agent_qa.go:187` 与 `session_qa_helpers.go:234` 的 ops 特判；旧 `OpsMode` 预设在 resolve 时映射到新字段。
  5. 运维工具补齐 `policy.Risk` 声明（3 个工具均为 `RiskProbe`，§3.6），并按 §3.5 的注册前提接入统一注册链；旧 `EnableReadonlySSH` / `EnableKBConflictReport` 作为兼容映射自动展开。一次性数据迁移将 `remote_debug` Agent 的 `AccessLevel` 回填为 `read_only`（已显式配置为其他值的输出告警清单，不覆盖）。
  5a. 按 §3.8 实现冲突上报准确性留存：`answer_feedback` 加列、判定接口、`ops_conflict` 关闭前强制判定、统计接口、前端判定控件与筛选。
  6. `IsAgentMode()` 去除对 `OpsMode` / `OpsPolicy` 的隐式判断：一次性数据迁移把已启用运维工具的 Agent 的 `AgentMode` 显式回填为 `smart-reasoning`，之后 `AgentMode` 为唯一真相源。
  7. 实现 `ResolveEffectiveConfig` 与 `EffectiveConfigSnapshot`（完整内容 + `config_sha256` + `prompt_sha256`），写入 Langfuse metadata 与 `incident.json`。
- **验收标准**：
  - 现有 `opsinspect`、`im/ops_inspect_test.go`、`channel_kb_scope_test.go` 及自定义 SQLite 迁移单测全部通过；
  - 新增回填迁移的 dry-run 与幂等测试；对 `qa_only` / `remote_debug` 各一个企微渠道做迁移前后行为对比（会话归属、私聊拦截、斜杠命令、文件入库）完全一致；
  - 新建普通问答 Agent 可配置 `BoundaryStrategy` 与无 Rerank 降级，无需勾选 `ops_mode`；
  - Web 端未过门禁的会话中不会注册 `ops_*` 工具；
  - `read_only` 档位下 `ops_preflight_triage` / `ops_readonly_ssh` / `ops_report_kb_conflict` 仍可调用且不触发审批，MCP 写工具与 Wiki 写工具不提供给模型；
  - `ReportKBConflict` 不产生任何知识库写入；`ops_conflict` 反馈未判定时无法关闭；统计接口返回正确的准确率；
  - 启用冲突上报但绑定 0 个或多个 KB 的 Agent 保存失败。

### Phase 2：Agent 级评测执行器 + 离线回放底座（2–3 周 · 打通评测飞轮）
- **核心改动**：
  1. 实现 `AgentEvalRunner` 与结果持久化表（关联 `config_sha256`），提供 `override_kb_ids / override_retrieval / override_model / override_oracle_contexts`。
  2. 抽出 `RemoteCommandExecutor` 接口并实现 `RecordedReplayExecutor`，支持离线工单回放跑 `pass@3 / pass^3`。
  3. 对照实验先采用 **“克隆 Agent + 改一个变量 + 比对快照 diff”** 或 override 方式进行，不依赖 Profile 表。
  4. 现有 `POST /api/v1/evaluation` 保留用于纯 RAG 横评，结果同样持久化。
- **验收标准**：不修改 Agent 本体，仅通过 override 即可完成一轮 `qa_only`（Stage A：换 KB；Stage B：换模型）+ `remote_debug`（离线回放）对照实验，产出带 `config_sha256` 的帕累托对比表。

### Phase 3：Profile / CapabilityPack 表化与 ContextGate 泛化（按需触发）
- **触发条件**（满足任一）：接入第 3 类工具型机器人；同一租户内需维护的 Agent 变体 ≥ 5 个且存在大量重复配置；Stage B 结论需要跨多个 Agent 批量切换模型。
- **核心改动**：
  1. 新增 `model_profiles` / `model_profile_revisions`、`retrieval_profiles` / `retrieval_profile_revisions`（revision 表只追加）及 CRUD API；`CustomAgentConfig` 新增 Profile ID 与指针型 Override，运行时 **Dual-Read**（有 ProfileID 读 Profile + Override，否则回退内联字段），合并逻辑只存在于 `ResolveEffectiveConfig`。
  2. 将 `OpsPolicy` 中的 `RequireONES* / RequireNPC* / TicketSwitchMode / PersistWorkspace` 与运维工具正式抽象为 `CapabilityPack + ContextGateSpec`；`AgentType=data-analysis` 迁为 `data-analysis` Pack。
  3. 将 `OpsIncidentContext` 扩展为通用 `ChannelContextState`（不同 `ExtractorID` 写入自定义槽位 JSON）；`BuildRuntimeContextBlock` 按 `RenderSlots` 渲染，`{{ops_context}}` 升级为 `{{context.*}}`（保留别名）。
  4. 前端 `AgentEditorModal.vue` 删除硬编码 `buildPresetOpsPolicy`，改为由后端 Pack 元数据动态渲染；Profile 选择 + 展开微调。
- **验收标准**：新增第 3 类工具型机器人时，无需修改 `CustomAgentConfig` 结构体和 `im/ops_inspect.go` 核心路由代码；任一历史快照可通过 `config_sha256` 还原。

---

## 7. 架构拍板结果（2026-12-23 定稿）

| 编号 | 决策点 | **已定方案** | 落地位置 |
| :---: | :--- | :--- | :--- |
| D1 | Profile 权限范围（Phase 3） | 暂按默认：租户管理员统一维护，普通成员引用 + 指针 Override 微调；Phase 3 启动前可复议 | Phase 3 |
| D2 | 冲突上报目标 KB | **启用冲突上报的机器人只对应 1 个知识库**，该 KB 即上报目标与最终入库目标；不再读取渠道 KB，不接受模型传入 KB | §3.3、§3.9 |
| D3 | `ModelProfile.RoutingPolicy` 落地时机 | 仅预留字段结构，待首轮 Stage B 帕累托实验数据后再实现触发器 | Phase 3 之后 |
| D4 | `thread` 模式渠道回填 | **不适用**：运维机器人当前仅基于企业微信实现，企微无 thread；回填只做 `user → group`，异常渠道跳过并告警 | §3.4 |
| D5 | `ops_report_kb_conflict` 在 `read_only` 下的去留 | **保留且无需审批**（`RiskProbe`）；**禁止直接写知识库**；每条上报由管理员判定准确 / 不准确并留存，作为后续考核数据；`remote_debug` 不具备 MCP / Wiki 写能力（选项 A，`AccessLevel=read_only`） | §3.6、§3.8 |

---

## 附录 A：v1 → v2 修订记录

| 编号 | v1 内容 | v2 修订 | 依据 |
| :---: | :--- | :--- | :--- |
| R1 | 问题 #6 认为渠道 KB 导致 Web / 企微检索口径不一致；D2 建议废弃 `IMChannel.KnowledgeBaseID` | 改为“写入目标 KB 语义未显式化”；保留该字段；D2 改为冲突上报目标 KB 是否独立 | `service.go:3421` 注释、`channel_kb_scope_test.go`、`service.go:2062` IM 问答 kbIDs 留空由 Agent 决定 |
| R2 | `BlockDirectKBWrite` → `BlockedSlashCommands` + `AccessLevel=read_only` | → `BlockedSlashCommands` + 新增 `AutoIngestFiles`；不映射 `AccessLevel` | `service.go:2076-2082` 文件入库分支；`AccessLevel` 只作用于 Agent 工具 |
| R3 | `qa_only` 渠道示例为 `SessionMode: "user"` | 改为 `"group"`，新增 §3.4 一对多回填规则 | `policy.go:83` 所有预设默认 `GroupSharedSession=true` |
| R4 | Phase 1 直接把 `ops_*` 作为标准可选工具 | 新增 §3.5 注册前提（需门禁 `TurnContext`） | 运维工具运行时依赖 `TurnContextFromContext` |
| R5 | 审计未覆盖 | 新增 #8 `IsAgentMode()` 隐式改写、#9 `BuildRuntimeContextBlock` 依赖 OpsMode；Pack 新增 `ForcesReAct` / `RenderSlots` | `custom_agent.go:708-719`、`policy.go:208-229` |
| R6 | 未定义运维工具风险 | 新增 §3.6 与 D5 | `internal/agent/policy` 依赖工具 `Risk` |
| R7 | Phase 2 “扩展 `/api/v1/evaluation` 关联 Profile” | 新增 `AgentEvalRunner`，现有接口保留做纯 RAG 横评 | `evaluation.go:133` 入参不含 Agent |
| R8 | Stage A 只切 `RetrievalProfile` | 新增 `override_kb_ids`；`RetrievalProfile` 明确不含 KB 选择 | KB 形态是 `kb.Capabilities()` 属性 |
| R9 | Override 未定义语义 | 新增 §3.1：Override 一律指针，合并集中于 `ResolveEffectiveConfig` | 现有字段多为非指针值类型 |
| R10 | `Revision int` 可变行 + 快照只存版本号 | revision 表只追加；快照存完整生效配置 + `config_sha256` | 可变行无法还原历史版本 |
| R11 | `AgentType` 去向未说明 | 新增 §2.2：检索语义并入 `RetrievalProfile.Strategy`，`data-analysis` 并入 Pack | `custom_agent.go:78-96` |
| R12 | 删除 `SystemPromptRev` | 追溯统一依赖 `prompt_sha256` | YAML 由 git 版本化，DB 私有 Prompt 无版本号 |
| R13 | Phase 1 标注“零表结构破坏”但新增列 | 改为“仅增量加列，不删改现有列” | 表述一致性 |
| R14 | Phase 2 先做 Profile 表 | Phase 2 改为评测执行器 + 回放；Profile/Pack 表化移至 Phase 3 并给出触发条件 | 仅 2 个机器人，避免过度设计 |

## 附录 B：v2 → v3（定稿）修订记录

| 编号 | 修订 | 依据 |
| :---: | :--- | :--- |
| S1 | 两个 SSH 工具风险等级由 `read` 更正为 `RiskProbe`；冲突上报工具定为 `RiskProbe` | `internal/agent/policy/policy.go` 风险枚举；D5 |
| S2 | 新增 §3.8 冲突上报准确性留存（判定列、强制判定、统计接口、前端控件） | D5 |
| S3 | 新增 §3.9 冲突上报 Agent 单 KB 约束；上报目标固定为 Agent 唯一 KB；删除 `XBROTHER` 前端硬编码 | D2；`AnswerFeedbackDetail.vue:107` |
| S4 | 回填规则收敛为企微 `user → group` | D4 |
| S5 | `remote_debug` 的 `AccessLevel` 回填为 `read_only` | D5 选项 A |
| S6 | Phase 1 任务与验收标准同步上述变更 | — |

## 附录 C：实施偏离记录

| 编号 | 涉及章节 | 设计原述 / 待定项 | 实际最小偏离实现 | 理由与影响 |
| :---: | :--- | :--- | :--- | :--- |
| D-P1-1 | §5.1（快照存储选型） | 完整 `effective` 内容按 `config_sha256` 内容寻址去重存储，未限定具体表结构 | 新增轻量表 `effective_config_snapshots`（`config_sha256` 主键 + `prompt_sha256` / `agent_id` / `tenant_id` / `snapshot_json` / `created_at`），写入采用 `ON CONFLICT (config_sha256) DO NOTHING` | 最小侵入且天然支持 PostgreSQL / SQLite 双引擎内容寻址去重，与现网 `migrations/custom/` 完全对齐 |
| D-P1-2 | §3.8（冲突判定与统计路由） | 文档给出 `PUT /api/v1/answer-feedback/:id/verdict` 与 `GET /api/v1/answer-feedback/ops-conflict/stats`，而仓库既有管理接口位于 `/api/v1/admin/answer-feedback/...` | 在 `routes_feedback.go` 同时注册 `/api/v1/answer-feedback/...` 与 `/api/v1/admin/answer-feedback/...` 两组路由（均受 `g.FeedbackAdmin()` 保护）；其中 `/answer-feedback` 分组为避免与既有 `/:session_id/:message_id` 的 Gin 路由通配符名冲突，使用 `PUT /:session_id/verdict` 并在 `SetVerdict` 中兼容读取 `id` / `session_id` 参数 | 既 100% 满足设计文档契约路径，又兼容管理端 `/admin/answer-feedback` 路由惯例且无 Gin 路由冲突 panic |
| D-P1-3 | §3.5 & §6 Phase 1 验收 #4（Web 未过门禁工具注册） | §3.5 表格中 `ops_report_kb_conflict` 前提仅列“恰好绑定 1 个 KB”，而 §6 验收要求“Web 端未过门禁的会话中不会注册 `ops_*` 工具” | `registerOpsInspectTools` 对 `ops_report_kb_conflict` 同时校验“恰好绑定 1 个指定 KB（§3.9）”与“已过门禁（存在含 ONES 或 NPC 信息的 `TurnContext`）” | 消除两处表述边界差异，确保普通 Web 会话未过门禁时不向模型暴露任何 `ops_*` 工具 |
| D-P1-4 | §3.4（回填迁移与 dry-run） | 要求迁移放入 `migrations/custom/versioned/` 与 `migrations/custom/sqlite/`，并在迁移前支持 dry-run 输出受影响清单 | 同时交付幂等 SQL 迁移文件（PG `000014`、SQLite `000012`，含 PG `RAISE NOTICE`/`RAISE WARNING` 日志）与 Go `opsinspect.BackfillPhase1(ctx, db, BackfillPhase1Options{DryRun})` 工具函数及 dry-run/幂等单测 | SQL 迁移保障数据库升级即生效，Go 函数支持上线前程序化 dry-run 核验与自动化单测覆盖 |
| D-P1-5 | §3.8（冲突反馈审核过滤补齐） | 列表页支持按判定状态筛选 | 顺带修复既有 `AnswerFeedbackHandler.List` 与前端 `feedbackListState.ts` 中 `source` 筛选遗漏 `ops_conflict`（及 `admin_review`）的问题 | 保证前端列表页「来源 = 运维排查冲突」与「上报判定」筛选可实际生效 |
| D-P2-1 | §5.1 & §5.3（Phase 0 Oracle 上下文快照区分） | `EffectiveRetrievalConfig` 未单列 Oracle 评测模式标识 | 在 `EffectiveRetrievalConfig` 新增可选字段 `oracle_context_mode`（`json:"oracle_context_mode,omitempty"`），仅在 `override_oracle_contexts` 非空时置 `true` | 生产非评测请求因 `omitempty` 保持 Phase 1 `config_sha256` 100% 不变；Phase 0 Oracle 对照实验可生成独立 `config_sha256` 并在 `/compare` diff 中显式展示 |
| D-P2-2 | §5.4（并发评测场景下的 `RemoteCommandExecutor` 注入） | 文档仅给出 `RemoteCommandExecutor` 接口定义，未说明并发 HTTP 评测与现网流量的隔离方式 | 除 `opsinspect.Service.SetExecutor` 外，补充上下文作用域注入 `WithRemoteCommandExecutor(ctx, exec)`；`CommandResult` 设为 `sshguard.ExecuteResult` 类型别名，并在 `Service` 调用 Executor 前强制执行全部 `sshguard` 校验 | 并发离线回放评测不会污染现网共享单例 `opsinspect.Service` 的 `LiveSSHExecutor`，且在回放模式下绝不绕过 `sshguard` |
| D-P2-3 | §5.2 & §5.3（Agent 评测 API 鉴权与执行模式） | 要求评测态覆盖入口仅 Admin / Eval Key 可用 | 新增 `/api/v1/agent-evaluations` 4 个接口统一挂 `g.Admin()`（JWT）与 `apiKeyRunEvaluations(apiKeyFullAccess())`（API Key `run_evaluations` 权限）；`POST` 默认异步返回 `run_id`，支持 `sync: true` 同步返回完整详情 | 复用仓库既有 `APIKeyCapabilityRunEvaluations` 与 RBAC 守卫体系，无平行鉴权逻辑，同时兼顾长任务异步执行与快速/CI 同步回归 |
| D-P3-1 | §3.2 & §7 D1（Profile / Pack API 鉴权矩阵） | 设计定稿 D1 仅约定租户管理员维护写操作、成员可读/引用，未逐项列明 API Key capability | `/api/v1/model-profiles`、`/api/v1/retrieval-profiles` 写接口挂 `g.Admin()` + `apiKeyManageAgents(apiKeyFullAccess())`；读接口（含 `/revisions`）与 `GET /api/v1/capability-packs` 挂 `g.Viewer()` + `apiKeyReadAgents(apiKeyManageAgents(apiKeyChat(apiKeyFullAccess())))` | 与 `routes_agent.go` 及 `router_api_key_capabilities_test.go` 守卫矩阵 100% 对齐，避免引入平行权限概念 |
| D-P3-2 | §3.2 & §5.1（检索形态 `strategy` 快照兼容） | `RetrievalProfileRevision` 新增 `strategy`（`chunk_rag\|wiki\|hybrid_rag_wiki`），未说明对 Phase 1/2 历史内联快照哈希的影响 | 在 `EffectiveRetrievalConfig` 新增可选字段 `strategy`（`json:"strategy,omitempty"`），仅当 Agent 绑定 `RetrievalProfile` 或显式设置 `RetrievalOverride.Strategy` 时写入 | 未绑定 Profile 的历史内联 Agent 因 `omitempty` 保持 Phase 1/2 `config_sha256` 100% 不变；绑定 Profile 的评测实验可在 `/compare` diff 中显式对比 `retrieval.strategy` |
| D-P3-3 | §6 Phase 3（`ChannelContextState` 与 `ops_incident_contexts` 双轨兼容） | 要求将 `OpsIncidentContext` 泛化为通用 `ChannelContextState` 并保持老数据零破坏 | 新增 `channel_context_states` 表与 `SlotExtractor` 注册表；`ones_npc_parser` 注册为内置 `SlotExtractor`，在 `im/ops_inspect.go` 中对 `ops_mode` 或 `ones_npc_parser` 能力包保留既有 `ops_incident_contexts` + 本地 `<项目>/<群会话>` 持久化链路，对其他任意新注册 `ExtractorID` 自动路由至通用 `EvaluateContextGate` + `channel_context_states` | 保证现网 `qa_only` / `remote_debug` 零行为变更，同时满足「新增第 3 类工具机器人无需修改 `CustomAgentConfig` 与 `im/ops_inspect.go` 核心路由」的验收标准 |
