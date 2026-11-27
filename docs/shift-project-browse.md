# Worker 接入 Shift 项目浏览

Worker 应通过现有的 CPS 通道，为 Pocket 和 Desktop 提供按分类读取的项目数据。新版 `codecho-shift` 继续管理项目数据，Worker 在同一个进程内调用它的 Go 接口并映射为界面所需的结构。已有的仓库、规约、技术决策、服务器、凭据、流水线和归因日志继续可浏览，新增「工作」分类，用来查看跨 Agent 工作项及其交接记录。

这份文档定义待实现的接口。下文的 `SHIFT_PROJECT_BROWSE_*` 和 `project_browse_v1` 尚未上线。界面按数据类别、过滤条件和顺序浏览，Agent 则通过 `shift_search_context` 按任务找证据。两条路径读同一份数据，采用各自的响应格式。

## 现状和职责

Worker 通过 `internal/store.Store` 持有同一个加密 SQLite 连接上的 Shift Store。接入新版工作项时，在打开数据库后由 Shift 初始化新增表。现有连接同步发送 `SHIFT_PROJECTS_SYNC`。详情处理器 `buildShiftProjectDetail` 一次读取全部七类信息，归因日志最多取最近 40 条。Pocket 的项目详情和 Desktop 的 Shift 检视栏均从这份响应取数据。现有处理器没有返回新版工作项或交接。见 [Worker Store](https://github.com/zl875136491/codecho-worker/blob/main/internal/store/store.go)、[项目控制处理器](https://github.com/zl875136491/codecho-worker/blob/main/internal/node/project_control.go) 和 [CPS 项目类型](https://github.com/zl875136491/codecho-worker/blob/main/pkg/cps/payloads.go)。

```mermaid
flowchart LR
    UI["Pocket / Desktop"] -->|"CPS 按分类读取"| Worker["Worker 项目浏览"]
    Worker -->|"Go 查询接口"| Store["Shift 项目数据"]
    Worker -->|"Git 按需读取"| Git["已登记的仓库"]
    Agent["托管或独立 Agent"] -->|"MCP / CLI 按任务搜索"| Shift["Shift 启动摘要、搜索与交接"]
    Shift --> Store
```

- **Shift** 负责项目、仓库、规约、ADR、基础设施、工作项与交接的持久化，及其查询、排序和过滤语义。新增分页查询也放在 Shift 模块。现有的 `ListWorkItems` 和 `ListHandoffs` 只支持限量读取，接入时为它们补齐带游标的查询。Worker 继续使用共享 Store。
- **Worker** 负责设备会话、项目所有者路由、CPS 请求校验、按需补充 Git 状态和 DTO 映射。入口放在 `internal/node/project_browse.go`，在 [dispatch.go](https://github.com/zl875136491/codecho-worker/blob/main/internal/node/dispatch.go) 注册。把现有项目控制处理器里可复用的映射抽成小函数，供旧详情和新浏览使用。
- **客户端** 负责分类导航、筛选、分页、刷新和显示。界面通过 CPS 读取结构化信息，直接处理列表及详情类型。MCP、CLI 子进程、Agent prompt 和搜索索引都不在这条读链路上。

## 用现有分类树展示

| 界面分类 | `section` | 数据及显示方式 |
|---|---|---|
| 仓库 | `repositories` | 已登记仓库、主仓标记、角色和路径。模块与校验命令来自项目档案，可放在首页的 `meta.modules`。仅此分类响应 `refresh_git`，且只探测当前页仓库。 |
| 规约 | `rules` | 规约文字、分类、规则强度、环境、启用状态和匹配模式。可按环境和启用状态浏览。 |
| 技术决策 | `decisions` | 主题、决策、理由、状态及替代记录 ID。保留已替代的决策以供查阅。 |
| 服务器 | `servers` | 服务器名称、环境、主机或 SSH 别名、服务、部署位置和审批标记。 |
| 加密凭据 | `credentials` | 只使用 `ListShiftCredentialsMeta` 返回的键名、环境、提供方、暴露策略及掩码预览。 |
| 流水线 | `pipelines` | 配置中的仓库、目标服务器、步骤与审批条件。浏览不运行流水线，原有执行操作继续走项目变更入口。 |
| 归因日志 | `activity` | 保留 Worker 已有的 Agent 事件和时间线。列表显示类型、来源、摘要和时间；分页不附带原始会话或命令输出。 |
| 工作 | `work_items` | 以 `work_item_id` 显示标题、目标摘要、状态、所属仓库及最近更新时间。可按打开/关闭筛选。多个进行中的任务同时列出，由用户选择。 |
| 工作 → 交接历史 | `handoffs` | 要求 `work_item_id`。按发布时间倒序显示交接 ID、发布者标签、摘要、最后一次校验状态、分支及 HEAD。 |
| 工作 → 交接详情 | `handoff` | 要求 `handoff_id`。展示完成项、工作笔记、下一步、阻塞、证据、校验和发布时的 checkout。用户选定接手仓库后，可按需查看缺失或不同的文件。 |

「归因日志」回答发生了什么，「工作」回答接下来要做什么。交接中的工作笔记属于作者报告，显示在任务详情内，不进入规约或正式 ADR 列表。保留现有 Pocket 项目详情的底栏布局和交互规范；「工作」可以先从项目头部的入口进入工作列表，由 Pocket 和 Desktop 决定最终导航位置。

## CPS 接口

保留 `SHIFT_PROJECTS_SYNC` 作为项目列表和概览入口。分类浏览通过独立请求读取，不触发项目列表重新同步或全量详情读取。旧客户端继续使用 `SHIFT_PROJECT_DETAIL_REQ/RESP`。新客户端通过新增的 `WORKER_INFO.features` 可选数组检测 `project_browse_v1`，然后才发送 `SHIFT_PROJECT_BROWSE_REQ`。能力放在 Worker 级别，和驱动清单及模型无关。

请求字段如下，放在现有 CPS `data` 中。无需为项目浏览伪造会话 ID。

```json
{
  "request_id": "browse-42",
  "project_shift_id": "shf_example",
  "section": "work_items",
  "status": "open",
  "limit": 30
}
```

- `request_id`、`project_shift_id` 和 `section` 必填。项目使用同步列表中的稳定 ID。收到未知 ID 时返回错误，不按名称、当前会话或唯一项目回退。
- `limit` 默认 30，最大 100。`cursor` 是上页返回的不透明游标。Worker 校验游标对应的项目、分类、过滤条件和排序。客户端在条件改变或主动刷新时从第一页开始。
- `tag` 适用于规约、服务器、凭据和流水线。省略时展示所有环境；指定环境时展示该环境及项目通用项，并保留每条记录原有的标签。`status` 的取值按分类校验，规约接受 `active/inactive`，决策接受 `active/superseded`，工作项接受 `open/closed`。省略时不筛选。其他分类不接受这些参数。
- 规约、决策和流水线可选传 `item_id` 读取一条记录。`item_id` 和 `cursor` 互斥。列表里的长字段可先返回摘要，详情返回界面需要的字段。首版仍可沿用现有完整详情接口为旧编辑表单取原始配置。
- `handoffs` 必须传 `work_item_id`；`handoff` 必须传 `handoff_id`，也可同时带 `work_item_id` 供 Worker 校验归属。可选的 `compare_repo_id` 只用于交接详情，必须是该项目已经登记、在本机可访问的仓库。

`SHIFT_PROJECT_BROWSE_RESP` 回显请求 ID、项目 ID 和分类。每个分类的 `items` 由明确的 DTO 解码，通过 `section` 区分。单条详情也用同一响应，其 `items` 恰好有一条。

```json
{
  "request_id": "browse-42",
  "project_shift_id": "shf_example",
  "section": "work_items",
  "ok": true,
  "items": [
    {
      "id": "work_example",
      "repo_id": "repo_example",
      "title": "补齐重试契约测试",
      "status": "open",
      "created_at_ms": 1795759200000,
      "updated_at_ms": 1795759260000
    }
  ],
  "next_cursor": "opaque-token"
}
```

- 无数据时返回 `ok: true, items: []`；没有下一页时省略 `next_cursor`。读取失败保留同样的关联字段，返回 `ok: false` 和 `error: {code, message}`。建议使用 `INVALID_ARGUMENT`、`INVALID_CURSOR`、`NOT_FOUND` 和 `BROWSE_UNAVAILABLE`。跨项目引用按 `NOT_FOUND` 返回。错误文案应适合界面显示，数据库错误留在本机日志。
- 使用键集分页，排序必须包含唯一 ID 作为最后一项。工作项可按 `created_at_ms DESC, id DESC` 稳定分页，更新时间用于显示；交接和归因日志按发布时间倒序。分类页是当前数据的连续读取，不承诺跨请求维持数据库快照。客户端按 ID 去重，刷新时重置游标。
- 设定 64 KiB 的单页 JSON 预算。长规则、流水线和交接内容应以有明确截断标记的摘要或单条详情提供，游标以最后实际返回的记录为准。单条超长时仍应能够推进分页，并标识字段被截断；不能返回一个永远重复的空页。
- 通过已配对设备的既有直连或 Pipe 加密链路返回给请求方。`BROWSE_RESP` 不广播，也不进入持久化可靠发件箱；视图断线后重新请求。显式在 [Action.Reliable](https://github.com/zl875136491/codecho-worker/blob/main/pkg/cps/message.go) 中覆盖读取动作的可靠性，沿用 `n.reply` 发送关联响应。在 [CPS 规范](https://github.com/zl875136491/codecho-worker/blob/main/spec/cps-v1.md) 补上动作、字段及传输语义。

## Worker 实现和客户端接线

1. **确认依赖版本。** Worker 构建必须使用包含 `EnsureWorkItems` 与新版工作模型的 Shift。新表由 Shift 在现有数据库中初始化，保持 Worker 既有数据库版本。用临时数据目录检查已有项目启动后可同时查询旧分类和新工作项。
2. **补齐 Shift 分页读取 API。** 在 Shift Store 中补充按项目、分类过滤和游标读取的方法，查询上限为 `limit + 1`。交接历史按 `project_id + work_item_id` 查询，详情按 `project_id + handoff_id` 取记录。列表首版无需给每条工作项单独查最新交接；如果界面需要摘要，用批量投影。对已有有界分类可先复用查询并保持确定排序，对增长型工作项、交接和归因日志在数据库分页。
3. **实现 Worker 分类适配。** 复用现有 DTO 与映射；给工作项、交接摘要和交接详情定义 CPS 类型。CPS 类型只映射所需字段，不直接序列化 `store.Handoff`。校验请求、查询一项分类、组装响应，读取错误显式返回。项目列表可继续复用现有概览，分分类读取时不要调用 `buildShiftProjectDetail`。同样不要为了浏览而执行 profile 重新扫描。
4. **按需计算 checkout 对比。** 复用 Shift 现有的交接比较逻辑，在模块内提取窄的比较接口。Worker 解析 `compare_repo_id` 并验证项目归属和实际登记路径后才调用。未指定时只展示发布快照。向客户端返回 commit 关系、缺失/不一致路径及比较不完整标记，不发送原始指纹、暂存区指纹或 Git 目录内部标识。比较不搬运源码或应用补丁。
5. **接上界面和刷新。** CPS Codable 定义放在 `codecho-pocket/Sources/PocketCore/Messages.swift`，Desktop 已引用同一个 PocketCore 包。Pocket 在 `App/Pocket/SessionStore+Projects.swift`、Desktop 在 `Sources/CodechoDesktop/State/SessionStore+Projects.swift` 添加请求和响应路由。页面对应 `ProjectDetailView.swift` 和 `ShiftProjectInspectorView.swift`。以 Worker ID、项目 ID、分类和筛选作为缓存键，按请求 ID 丢弃过期回包。只加载当前分类和后续页。区分未加载、空结果、错误和带缓存的离线状态。
6. **接上写后可见性。** 现有项目变更继续使用 `SHIFT_PROJECT_MUTATE`。客户端收到成功响应后使相关分类失效并重读，同时兼容旧的完整详情回包。MCP/CLI 可能直接写同一个数据库，首版在打开或切回分类且缓存过期、手动刷新或重新连接时从源读取；单靠 Worker 的 `announce` 覆盖不到独立进程写入。首版不要求所有写入实时推送。若后续需要实时通知，用 Shift 数据提交后的变更信号，只推受影响的分类 ID 和版本，客户端再拉当前页。

凭据类别必须明确使用掩码投影，浏览路径不得调用解密。交接列表、错误和调试日志同样应避开凭据值、原始会话与完整命令输出。对文本字段使用普通文本呈现。已配对设备是现有传输信任边界，项目和记录的归属检查用于阻止页面串数据，不能用项目 ID 代替设备鉴权。

## 验收

- **分类查询**：有两个项目且每个项目均有记录。切换任一分类时只读所选项目和类别；跨项目的工作项、交接或游标失败；没有结果和存储错误显示为两种状态。
- **分页和界面**：多页列表顺序确定，快速切换 Worker、项目和分类时旧回包不会覆盖当前页面。旧客户端配新 Worker 仍能打开原详情；新版客户端连旧 Worker 走旧详情并隐藏新版工作入口。
- **真实写回**：使用独立 Agent 通过 Shift MCP 发布交接，再在 Pocket 或 Desktop 刷新「工作」。能看到任务 ID、交接链、最后一次校验及下一步。选中接手仓库后，缺失的未提交文件被如实标记。旧归因日志和正式 ADR 不因发布交接而改写。
- **执行边界**：抓取解密后的测试响应，确认凭据始终只有掩码元数据；浏览没有执行流水线、运行 Agent 或启动 MCP。只有仓库分类显式刷新时才探测当前页 Git 状态；交接对比由选择接手仓库单独触发。
- **仓库校验**：Worker 增加 handler、映射、分页范围和新旧客户端兼容测试，调用 `./scripts/check`。变更 CPS 时，从 Worker 同步 [共享协议与规范](https://github.com/zl875136491/codecho-worker/blob/main/docs/cps-sync.md) 到 Pipe，并执行根目录的 `./scripts/check-all`。Pocket 和 Desktop 同时验证共享模型可解码且无未知动作退化。
