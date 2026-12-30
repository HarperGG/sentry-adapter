# Sentry 用户反馈适配器

这是一个 Go 服务，接收 Sentry 用户反馈 webhook，在指定项目创建 Teambition 任务。开启 AgentOS 后，适配器为允许项目中的平台异常、数据问题和用户选择的“其他”创建分析作业，通过校验的报告发送到钉钉群。[架构与实现](docs/architecture.md)

## 钉钉群 /anno 同步排障

小助手开发同事可直接查看[智驾小助手 /anno 接入文档](docs/dingtalk-anno-api.md)，其中包含命令处理、请求与响应示例及联调步骤。

智驾小助手收到群里的 `/anno` 命令后，调用 `POST /api/v1/anno/analyze`，等到 HTTP 请求完成，将成功响应的 `reply` 作为 Markdown 发回原群，保留段落间的空行。群和用户权限由小助手校验。适配器不创建 Teambition 任务，不写入反馈队列，也不调用固定群 webhook。

问题中同时有数据集 ID 和页面报错、保存失败、白屏、请求超时等明确技术线索时，适配器在允许项目中按 `dataset_id` 直接检索最近 7 天的 Sentry 异常。Issue 列表和事件列表均使用 `statsPeriod=7d`。最多检查 5 个 Issue，每个读取最多 2 条事件，取首条数据集匹配且有可用异常摘要的事件。检索限时 15 秒。适配器把脱敏摘要交给 AgentOS 比对报错、品类、云和操作，未取得候选时仍可由 Agent 的只读工具查找。只有结算失败、数据准备失败、任务卡住等业务状态时，按描述初判。

生产对应 `anno-dev`。需要同时排查预发和生产时，设置 `ANNO_ALLOWED_PROJECTS=anno-pre,anno-dev` 并确认适配器的 Sentry 账号可以读取这两个项目。启动日志的 `allowed_projects` 显示生效范围。排查漏匹配时，查看 `anno Sentry search` 的候选数量、`anno Sentry search incomplete` 的查询错误，以及 `anno analysis complete` 中 Agent 返回的 `agent_basis` 和最终的 `basis`。

### 启用

1. 默认复用反馈 Agent `200004`。先在 AgentOS 将[群排障提示词](docs/agentos-anno-prompt.md)放在[已有反馈提示词](docs/agentos-feedback-prompt.md)之前并发布。保留只读 Sentry MCP，确认可按项目、标签检索 Issue，能查看具体 Event。若要隔离群查询的权限或发布节奏，可给独立应用使用同一份群排障提示词，设置 `ANNO_AGENTOS_APP_ID` 覆盖默认的 `AGENTOS_APP_ID`。

   发布时按上述顺序合并两个文件，替换同名旧规则。开头的【源码核对】同时适用于群排障和平台异常反馈。AgentOS 和适配器都更新后，`/anno` 才使用 `analysis_basis=code`。旧请求不带 `supports_code_basis=true`，仍按原有响应格式处理。

   **按需核对前端代码**。在 AgentOS 文件管理中将 [inspect_source.py](scripts/agentos/inspect_source.py) 上传到 `skills/git-pull-branch/scripts/`，与已有的 `pull_branch.py` 同级，再发布提示词。该脚本只在 AgentOS 的 Linux 工作区运行，依赖现有技能、dulwich 和裸仓库 `annotation_fro`，无需放到适配器容器。生产和环境未知参考 master，预发与测试参考 develop，实际发布版本以可核实的提交为准。结算或流转状态等纯业务问题跳过检索。

   验收时可在 AgentOS 工作区执行 `python3 skills/git-pull-branch/scripts/inspect_source.py master TSR 图片加载`。一次调用依次完成增量同步、核验提交和批量检索，最多返回四处带行号的片段。明确品类只查 `src/views/label/<模块>`，品类未知用 `ANY`。同步上限 13 秒，扫描文件内容的时间预算 4 秒。若有可靠的发布提交，末尾可追加 `sha=<40位小写提交号>`，核对输出的 `READ` 是否为该提交。更新冲突、同步失败或无结果时降级，不使用旧缓存。30 秒是端到端性能目标，非硬超时。脚本测试使用 `python -m unittest discover -s scripts/agentos`，需安装 dulwich。

   代码引用仅由 AgentOS 报告，适配器校验引用格式、置信度及事件字段，不直接访问 GitLab。无可靠事件且命中代码时只返回低置信度初判，群消息不展示提交、文件路径或源码。工作区命令权限由 AgentOS 管理，提示词无法替代权限隔离。建议将脚本和凭据与其他数字人隔离，仅授予目标仓库只读权限。
2. 在私有 `.env.rca` 里配置以下变量，然后重新创建适配器容器。上游沿用 `AGENTOS_BASE_URL`、`AGENTOS_USER_ID` 和可选的 `AGENTOS_BEARER_TOKEN`。适配器的 Sentry 账号也需有候选项目 Issue 和 Event 读取权限。

   ```dotenv
   ANNO_ENABLED=true
   ANNO_ALLOWED_PROJECTS=anno-pre
   ```

   `ANNO_ENABLED` 默认为 `false`，开启后才注册路由。接口不校验调用方凭据，建议在网关仅允许小助手后端访问该路径。项目清单默认只开放预发 `anno-pre`，多个项目用英文逗号分隔，不接受 `*`。此接口独立于 `RCA_ENABLED`、`RCA_ALLOWED_PROJECTS` 和 `DINGTALK_WEBHOOK_URL`。项目清单限制适配器接受的结果，AgentOS 工具的实际读权限仍需在 MCP 侧限制。
3. 小助手、反向代理和负载均衡器需允许同步长请求，建议读取和空闲超时至少 13 分钟。适配器从发起分析到回查 Sentry 共等待最多 12 分钟，期间没有中间响应。调用方断开时取消上游 HTTP 请求。

### 请求与响应

`content` 可传命令之后的正文，也可保留 `/anno` 或 `@智驾小助手 /anno` 前缀。一次查询一个数据集，支持 `数据集ID：181238-abc`、`dataset_id=181238-abc` 等写法。没有数据集 ID 时仍按原问题分析。

```bash
curl -sS --max-time 780 "$ADAPTER_URL/api/v1/anno/analyze" \
  -H 'Content-Type: application/json' \
  -d '{"content":"预发环境，腾讯云，Driving_Lidar_seg，数据集ID：181238-abc，卡在质检后自动检查中，接口提示请求超时。"}'
```

模拟响应（仅展示格式）：

```json
{
  "analysis_status": "部分完成",
  "analysis_basis": "sentry",
  "category": "平台或接口",
  "analysis": "自动检查请求超时，页面在等待期限内没有收到结果。服务端可能仍在执行，也可能已经完成但结果没有回传，仅凭超时提示无法确认任务是否失败。",
  "confidence": "中",
  "confidence_score": 60,
  "sentry_url": "https://sentry.example.org/organizations/sentry/issues/42/",
  "next_step": "核对该时段自动检查服务的执行日志。",
  "reply": "🔍 **问题类型：平台或接口**\n\n**问题分析**\n\n自动检查请求超时，页面在等待期限内没有收到结果。服务端可能仍在执行，也可能已经完成但结果没有回传，仅凭超时提示无法确认任务是否失败。\n\n**置信度：** 中（60/100）\n\n**建议排查**\n\n1. 核对该时段自动检查服务的执行日志。\n\n[查看 Sentry 异常](https://sentry.example.org/organizations/sentry/issues/42/)"
}
```

每个请求使用独立会话，等到 AgentOS 返回完成标记和结构化报告。报告引用具体异常时，适配器回查数字 Issue ID、所属项目及精确 Event ID。有数据集 ID 时，按 `dataset_id` 标签、`contexts.feedback_details.dataset_id`、`contexts.annotation_task.datasetId` 的优先级核对完整值。验证通过后才返回 `analysis_basis=sentry` 和链接。核对不符时丢弃匹配结论，按原问题中的明确现象尝试分流。

仅依据描述的初判返回 `analysis_basis=description`，状态为“部分完成”，置信度为低（30/100）。确实无法判断方向时返回 `analysis_basis=insufficient`，状态为“信息不足”，分数为 `null`。两者均返回 HTTP 200，省略 `sentry_url`。分数代表证据强度。

分析期间上游调用失败、报告无效或适配器超时，连接可写时返回 HTTP 200、`analysis_status=分析失败` 和 `analysis_basis=failed`。小助手照常转发 `reply`。按业务状态统计失败，避免只监控 HTTP 5xx。输入错误和限流仍返回非 200，响应含 `error` 和 `reply`。HTTP 400 表示输入无效，413 表示请求超过 16 KiB，415 表示媒体类型错误，429 表示该实例的 8 个并发名额已满。

`/anno` 只从已正常结束的 AgentOS 正文提取一份完整的 JSON 报告，允许前后带说明文字或 Markdown 围栏。空正文、截断、多个对象或未通过结构校验时，查看 `anno analysis failed` 的 `stage` 和 `error`。完成和失败日志均含 `agentos_session_id`（未建会话时为空）、`reply_bytes`（助手正文的 UTF-8 字节数）、`agentos_ms` 和 `duration_ms`（含 Sentry 检索和核验的总耗时）。日志不保存问题原文、报告正文或工具输出。

## 用户反馈分析与群通知

应用 `200004` 已发布的系统指令见[反馈分析提示词](docs/agentos-feedback-prompt.md)。调整报告字段时，需同步更新 AgentOS 的系统指令与适配器的报告校验。

| Sentry 已核实的反馈 | AgentOS 分析与钉钉通知 | Teambition 建卡 |
| --- | --- | --- |
| 平台异常 `platform_bug` | 分析初步原因、问题分类和置信度 | 仅 `SENTRY_PROJECT`，按品类指派 |
| 数据问题 `data_issue` | 整理现象、已知或待核实的影响范围及下一步核查动作 | 仅 `SENTRY_PROJECT`，指派数据问题负责人 |
| 其他 `other` | 用户明确选择“其他”时给出建议分类、分流依据和下一步。建议归为需求建议时，分流到此结束 | 仅 `SENTRY_PROJECT`，按原分类建卡，留待指派 |
| 需求建议 `suggestion` | 跳过 AI 分析与钉钉分析通知 | 仅 `SENTRY_PROJECT`，按需求建议规则指派 |

本部署按 Sentry 项目区分环境。`anno-seg-test` 是测试项目，`anno-dev` 是线上项目。适配器以 Sentry Issue API 返回的项目 slug 精确匹配分析清单。已启用项目的腾讯云、火山云和未标明云环境的反馈均可分析。每个来源项目需要投递 webhook，并允许适配器与 AgentOS 的 Sentry MCP 读取 Issue 与 Event。

首期仅启用测试项目，在部署目录的私有 `.env.rca` 中使用以下配置。Compose 在真实及模拟建卡模式下都会加载这个文件，需使用 Compose 2.24 或更高版本。[Compose 可选环境文件](https://docs.docker.com/reference/compose-file/services/#required)

```dotenv
RCA_ENABLED=true
RCA_ALLOWED_PROJECTS=anno-seg-test
DINGTALK_WEBHOOK_URL=<群机器人的完整 HTTPS webhook>
```

总开关 `RCA_ENABLED` 默认为 `false`。开启后，未填写项目清单时默认只处理 `anno-seg-test`。上线时将清单改为 `anno-seg-test,anno-dev` 并重新创建适配器容器。如果需要放开当前组织内所有已接入项目，可显式设为 `*`。

清单同时控制分析和发群。移出清单的项目会暂停领取已排队的分析和待发送报告，重新加入后从原阶段继续。关闭期间新收到的该项目反馈跳过分析，开启后不会自动补跑。

应用默认使用 `AGENTOS_APP_ID=200004`、`AGENTOS_USER_ID=sentry-adapter`，网关为 `https://prod-gateway-cloud.gwm-adas.com/armory-core/api/v1`。可用 `AGENTOS_BASE_URL` 覆盖网关地址。如果接入网关启用了 Bearer 鉴权，配置 `AGENTOS_BEARER_TOKEN`。机器人地址与 Bearer token 也支持通过对应的 `_FILE` 变量指定容器内的凭据文件。修改配置后重新创建适配器容器。

适配器为每次分析建立独立的 AgentOS 会话，传入原始反馈类型、Sentry 项目、Issue、反馈链接和反馈事件 ID。反馈有明确的关联错误时，适配器按项目和关联错误 ID 读取该次异常，将精简的诊断信息交给 Agent。读取失败时仍传关联 ID，供 Agent 通过 Sentry MCP 回查。适配器的 Sentry token 需要能读取对应项目的事件，例如具有该项目的 `project:read` 权限。[Project Event API](https://docs.sentry.io/api/events/retrieve-an-event-for-a-project/)

AgentOS 按原始反馈类型返回结构化 JSON。平台异常使用根因报告，数据问题使用 `feedback_summary.impact` 记录影响范围，其他反馈使用 `triage.suggested_category` 和 `triage.reason` 记录分流建议。历史 `bug`、`defect` 按平台异常处理。`feature_gap`、缺失或未知类型沿用建卡的人工分流规则，跳过 AI 分析。[Sentry Issue API](https://docs.sentry.io/api/events/retrieve-an-issue/) · [Issue Event API](https://docs.sentry.io/api/events/retrieve-an-issue-event/)

完整 JSON 保存在 `rca_jobs.report`。状态为“分析完成”或“部分完成”、通过该类型字段校验且至少有一条带引用的观察时，适配器发送群消息。标题显示反馈类型，并在有值时显示品类和数据集；正文附分析状态、问题、该类型的研判结果、一条证据、下一步及 Sentry 链接。报告为“信息不足”“分析失败”或缺少证据时，作业进入 `needs_review`。

作业按组织、项目和 Issue ID 去重，每个 Issue 独立分析。机器人明确限流时重试发送已保存的报告；发送超时或回执不明确时进入 `uncertain`，可按 Issue ID 到群中核对。

按 Issue ID 查看两个分支的状态（示例中的数字替换为实际 ID）：

```sql
SELECT issue_id, project, status, task_id FROM feedback_jobs WHERE issue_id = '12345';
SELECT issue_id, project, feedback_type, task_type, dataset_id, status, analysis_attempts, delivery_attempts, last_error, report
FROM rca_jobs WHERE issue_id = '12345';
```

## 当前实现范围

已实现：

- `POST /webhooks/sentry/user-feedback`：对原始请求体验证 `Sentry-Hook-Signature`，过滤 `issue.created` 的 `FEEDBACK` 类别，也兼容 `event_alert.triggered`。当前 Sentry 配置使用的是前一种。
- 先写 PostgreSQL 去重作业，再返回 `202`；后台 worker 只读取 Sentry Issue 和 Event，不查询或下载截图。
- `content` 按 `【taskType: dataset_id】反馈分类：问题描述摘要` 生成，分类显示“平台异常／数据问题／需求建议／其他”。从描述中删除图片与链接地址、合并空白，摘要最多 60 个字符、完整标题最多 100 个字符。`note` 保留反馈原文、Sentry 链接及可选用户名。任务类型或数据集缺失时使用“未知任务类型／未知数据集”，摘要无有效文字时使用“问题详情见反馈”；反馈正文或链接缺失仍进入 `needs_review`。
- 通过独立 JSON 配置把 `platform_bug / data_issue / suggestion / other` 映射到四个 TB 分类标签，并按反馈业务页面 URL 的 `server` 参数追加“腾讯云”或“火山云”标签。平台异常沿用四位任务类型负责人，未命中时指派张优为；需求建议使用独立的张莹莹／武欣媛任务类型映射，未命中时使用该类别的固定负责人；数据问题使用固定负责人。每张卡片最多一名执行人。旧 `feature_gap`、未知或缺失分类归“其他”并记录待分流原因，其他类别仍建卡但不指派。
- Teambition 客户端默认向私有 `https://teambition.gwm.cn/gateway/appToken` POST `appId`、`appSecret`，缓存返回的 `appToken`，作为 `Authorization: Bearer <appToken>` 调用 `/gateway/v3/task/create`；距过期不足 100 秒时重新获取。可配置 `TEAMBITION_AUTH_MODE=local_jwt`，沿用本地签发 HS256 JWT 的方式。建卡 body 包含 `involveMembers`、`objectType=task`、共用场景 ID 和配置的下拉自定义字段；只有拿到明确 task ID 才记为成功。
- `mock` 模式不会写入 Teambition；真实模式第一版不调用截图上传接口，也不把截图放进任务的文件自定义字段。上传辅助代码保留供后续联调，当前业务链路不会使用。
- 建卡请求发出后发生超时、5xx 或响应不完整时进入 `uncertain`，不会自动再次建卡。

**尚未完成私有环境端到端联调**：反馈 Event 的分类字段和链接需要用一条 Sentry 26.6 真样例核对；新建卡请求中的 `tagIds` 和单人 `executorId` 需要在私有网关验证。截图上传暂不属于第一版链路。

## 目录

```text
cmd/adapter         HTTP 服务与 worker 入口
internal/webhook    Sentry Webhook 验签与解析
internal/sentry     Issue、Event 读取；截图辅助代码暂不使用
internal/teambition 在线 appToken / 本地 JWT、建卡与 Mock；上传辅助代码暂不使用
internal/store      PostgreSQL 作业与状态转换
internal/worker     反馈过滤、转换、失败分类
internal/routing    分类与环境标签和单人负责人配置、校验与解析
docs/architecture.md 架构与上线清单
config/credentials.env.example Teambition 应用凭据配置模板
config/feedback-routing.json 分类与环境标签、品类负责人和兜底负责人配置
```

## 配置文件

部署时使用以下配置，实际凭据只保存在部署主机：

| 文件                           | 内容                                                                                                                          | 是否提交                                     |
| ------------------------------ | ----------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------- |
| `.env`                         | 非敏感设置，包括 `SENTRY_PROJECT`、Teambition 目标项目与任务字段 ID                                                           | 否；由 `.env.example` 复制                   |
| `.env.rca`                     | 可选的分析开关、AgentOS 连接信息和钉钉机器人地址 | 否 |
| `config/feedback-routing.json` | 分类与环境标签 ID、负责人及其 `taskTypes`、兜底负责人；不包含密钥                                                             | 是                                           |
| `config/credentials.env`       | `TEAMBITION_APP_ID` 和 `TEAMBITION_APP_SECRET`，真实模式下由 Compose 注入为容器环境变量，用于在线获取 appToken 或本地签发 JWT | 否；由 `config/credentials.env.example` 复制 |
| `secrets/*`                    | 数据库密码与连接串、Sentry Webhook Secret、Sentry API Token                                                                   | 否；由 Compose secrets 挂载                  |

在 `.env` 中设置 `SENTRY_PROJECT` 为当前目标 Sentry 项目的 **slug**，并确保 Internal Integration 已在该项目安装且 Sentry API Token 有相应读取权限。改动后重新部署适配器；现有数据库中其他项目的作业不会因改配置自动迁移或重新处理。`TEAMBITION_PROJECT_ID` 是建卡目标项目，与 `SENTRY_PROJECT` 不同。

`config/credentials.env` 的值是 Teambition 企业内部应用的 Client ID 和 Client Secret。请只在本机私有文件中填写实际值，不要放到 `.env.example`、命令行参数或提交记录中。Compose 的环境变量可被拥有 Docker 管理权限的人查看，应限制部署主机和此文件的访问权限。程序同时支持 `TEAMBITION_APP_SECRET_FILE`，但本部署方式使用直接的 `TEAMBITION_APP_SECRET` 环境变量；两者不能同时设置。

`config/feedback-routing.json` 是标签与负责人映射的唯一来源，各字段含义如下：

- `feedbackTags` 必须包含四个反馈分类及其标签 ID。
- `owners` 配置平台异常的姓名、单个 `executorId` 和 `taskTypes`，保留原有四位负责人、42 个任务类型。必填的 `defaultPlatformExecutorId` 配置张优为（`6784ad2f4981b4ff9f939fe3`）；任务类型缺失或未命中时使用此人，包括 `PD_label`、`Tagging`、`TSR_AS` 等未配置类型。
- `suggestionOwners` 是需求建议独立的任务类型映射：张莹莹（`688b39a65ece6d764f3cac6d`）负责 `Lidar_seg`、`Lidar_seg_4D`、`Driving_Lidar_seg`、`TLR_4D`；武欣媛（`6a277b7030ff5045c8d8bfd8`）负责其余已列出的 38 种任务类型。这里的 `TLR_4D` 调整只影响需求建议，平台异常仍指派王建。
- `categoryOwners` 只允许 `data_issue`、`suggestion` 的单个固定负责人。数据问题直接使用其固定负责人；需求建议缺少或未命中任务类型时，使用此处配置的武欣媛。省略某类别的固定负责人时，该类别在没有任务类型匹配的情况下保持未指派并记录待分流原因。
- `environmentTags` 将业务页面 URL 查询串中的 `server` 代码映射到云标签 ID，只支持 `TC`、`HS` 两个键。`TC` 对应腾讯云（`6afaaa6ba182b75dece7c837`），`HS` 对应火山云（`6afaaa7a77889592b04252ab`）；`server` 缺失或未知时只保留分类标签。

任务类型、`server` 代码均忽略大小写并去除首尾空格。同一类别内任务类型重复配置、云代码键归一后重复、不支持的云代码、无效 ID 或未知配置字段都会阻止启动；平台异常与需求建议可以为同一任务类型配置不同负责人。用户和标签 ID 必须是 24 位十六进制值；此校验不代表已验证私有项目权限。升级旧配置时需补充 `defaultPlatformExecutorId`。

程序默认从 `config/feedback-routing.json` 读取，可用 `FEEDBACK_ROUTING_FILE` 指定其他路径。Compose 将仓库内配置只读挂载到 `/etc/sentry-adapter/feedback-routing.json`，并覆盖容器内路径；缺文件或内容无效时启动失败。修改文件后重启 adapter 生效，不需要重新编译程序；部署主机须保留该文件并允许容器用户读取。更新配置只影响尚未处理的作业，不会自动改派已有卡片。

建卡沿用已确认的共用 `scenariofieldconfigId`，`involveMembers` 使用操作人 ID，下拉 `customfields` 继续表示“标注平台”。分类标签及匹配的环境标签通过独立 `tagIds` 一次写入，不能替换成自定义字段选项 ID。负责人只来自路由配置，旧 `TEAMBITION_EXECUTOR_ID` 不再作为全局兜底。第一版无需配置截图文件字段。

| Teambition 建卡字段                  | 来源                                                                                                                 |
| ------------------------------------ | -------------------------------------------------------------------------------------------------------------------- |
| `content`                            | `【{taskType}: {dataset_id}】{反馈分类}：{清洗后问题描述摘要}`，例如 `【TLR_4D: dataset-1】需求建议：增加批量操作`       |
| `note`                               | 反馈原文、空行、Sentry 反馈链接；有用户名时最后一行追加 `用户名：<用户名>`；不搬运截图附件                           |
| `projectId`、`scenariofieldconfigId` | `TEAMBITION_PROJECT_ID`、共用的 `TEAMBITION_SCENARIO_ID`                                                             |
| `involveMembers`                     | `[TEAMBITION_OPERATOR_ID]`                                                                                           |
| `objectType`                         | 固定为 `task`                                                                                                        |
| `customfields`                       | 配置的下拉字段与选项；第一版不加入截图文件字段                                                                       |
| `tagIds`                             | 反馈分类标签 ID，加上业务页面 URL 的 `server` 在 `environmentTags` 中匹配的云标签 ID；不重复添加相同 ID             |
| `executorId`                         | 平台异常用 `owners` 或平台兜底；需求建议用 `suggestionOwners` 或固定负责人；数据问题用固定负责人；其他类别省略      |

反馈深链接使用 Sentry Issue API 返回的项目 slug、项目数值 ID 和 Issue ID，构成 `.../organizations/{org}/issues/feedback/?feedbackSlug={projectSlug}:{issueId}&project={projectId}`。缺少这些字段时回退到 API permalink 或普通 Issue 地址。

备注中的用户名使用 Sentry 反馈的 Issue API `metadata.name`，缺失时回退到 Event `contexts.feedback.name`；两处都没有时省略用户名行。`event.user.username` 不作为反馈用户名。

云环境来自反馈业务页面 URL：优先使用非空 `contexts.feedback.url`，仅在该字段缺失或空白时回退到 Event 的 `url` tag。只读取该 URL 查询串中唯一的 `server` 参数，去除首尾空格并转成大写后匹配 `TC`／`HS`。URL 无有效查询串、`server` 缺失、未知或重复时只写分类标签；不从正文、嵌套 URL 或 fragment 读取 `server`。Sentry 的 `environment` 只区分线上、测试、预发等部署环境，不作为云标签来源。

缺少任务元信息时使用标题兜底，并按上述规则使用兜底负责人；需使用固定负责人而该配置缺失时，记录分流提示并保持未指派。缺少反馈正文或最终生成的反馈链接时进入 `needs_review`，不会向 Teambition 发送建卡请求。创建结果不明确时仍进入 `uncertain`，不能通过重新建卡补标签或负责人。

## 使用 Make 构建与验证

本地构建需要 Go 1.27 和 GNU Make；部署还需要 Docker Compose。Windows 主机须先安装 GNU Make 并让 `go`、`make` 可从终端调用。

```bash
make help
make check
make build
make probe-build
make release VERSION=1.0.0
make docker-build IMAGE=sentry-adapter:1.0.0
# 需要发布到镜像仓库时：
make docker-build IMAGE=registry.example.com/team/sentry-adapter:1.0.0
make docker-push IMAGE=registry.example.com/team/sentry-adapter:1.0.0
```

`make check` 运行 Go 测试和静态检查；`make build` 生成适配器本机程序，`make probe-build` 生成本机联通性探针（Windows 均为 `.exe`）；`make release` 先运行 `check`，再生成两个程序的 Linux amd64/arm64 可执行文件及 `dist/<VERSION>/SHA256SUMS`。`make help` 列出所有目标。发布产物和镜像的版本由命令中的 `VERSION`、`IMAGE` 参数指定。`make deploy IMAGE=...` 在部署机编译并以该名称标记镜像；`make docker-build IMAGE=...` 可单独打镜像，随后用 `make deploy-image IMAGE=...` 部署已有镜像。`docker-push` 需指定已授权的镜像仓库地址。

## 用 Swagger 检查 Teambition 私有网关

在你已能用 Postman 调通私有接口的**同一台机器或同一网络环境**运行探针。它直接从主机访问 `TEAMBITION_TOKEN_URL`，不依赖 Docker 容器的网络。先在 `.env` 配好私有 URL、租户与操作人 ID，并在 `config/credentials.env` 放入 AppID、AppSecret，然后运行：

```bash
make teambition-check
make swagger
```

要检查 **Docker 容器内**的出站网络，可运行 `make teambition-check-docker`。它在独立的 Compose 诊断容器里执行一次 token 检查，不开放端口，也不需要先启动数据库或适配器。两次检查分别验证主机与容器的网络路径；容器命令仍只输出脱敏状态。若部署时使用了自定义 Compose 项目名，运行诊断命令时设置相同的 `COMPOSE_PROJECT_NAME`，以加入同名项目网络。

Docker 构建阶段默认从 `https://goproxy.cn` 下载 Go 模块，以避开部分节点访问 `proxy.golang.org` 的超时。`go.sum` 和 Go 校验数据库仍用于校验依赖。若需使用企业模块代理，可在执行 Make 命令时设置 `GOPROXY`，例如 `GOPROXY=https://内部模块代理 make teambition-check-docker`；`make docker-build` 与 `make deploy-real` 也支持这个变量。此设置只影响镜像构建，不改变运行时对 Teambition 的请求。

第一条命令只检查 `POST /gateway/appToken`，输出 HTTP 状态、分类及 token 有效期，不输出 token 或凭据。第二条命令启动只监听本机的 Swagger UI，打开 [http://127.0.0.1:8790/swagger/](http://127.0.0.1:8790/swagger/)，在页面中执行 **检查 appToken 接口**。Swagger 调用本地诊断服务，由服务端携带凭据请求 Teambition，浏览器不直接向私有网关发送密钥。如果有一条已存在的 Teambition 任务 ID，还可以执行 **检查已有任务读取接口**；它先取 token，再调用只读的 `GET /gateway/v3/task/query?taskId=...`，不会创建任务。[Teambition 任务查询接口](https://open.teambition.com/docs/apis/6321c6d2912d20d3b5a4a7b8)是该检查的协议依据。

| 探针结果                                                          | 含义                                                                            |
| ----------------------------------------------------------------- | ------------------------------------------------------------------------------- |
| `gatewayStatus=200` 且 `tokenReceived=true`                       | 当前运行环境能从私有网关取到 appToken                                           |
| `gatewayStatus=403`                                               | 已收到 HTTP 403；可能由私有网关或代理返回，结合该环境的 VPN、代理和访问策略排查 |
| `gatewayStatus=0`，`category=dns_error` / `tls_error` / `timeout` | DNS、TLS 或连接阶段未完成                                                       |
| `taskCategory=not_attempted`                                      | 取 token 未成功，因此尚未向任务查询接口发请求                                   |
| `taskStatus=200` 且 `taskCategory=ok`                             | 已有任务的只读查询成功；任务内容不会返回到浏览器                                |

Windows 上还可先执行 `Resolve-DnsName teambition.gwm.cn` 和 `Test-NetConnection teambition.gwm.cn -Port 443` 检查 DNS 与 TCP 443；两者成功只说明传输层可达，应用层以探针返回的 HTTP 状态为准。没有 GNU Make 时，可以直接运行 `go run ./cmd/teambition-probe -once` 或 `go run ./cmd/teambition-probe`。Swagger UI 的 JS/CSS 已打包在探针中，不依赖公网 CDN。

## 在 Sentry 宿主机上部署 Docker 镜像

当前 Compose 会启动适配器和它**自己的 PostgreSQL**，不会使用 Sentry 数据库；宿主机端口为 8787，默认只绑定 `127.0.0.1`。已有公网域名、由 CLB 直连节点 8787 的部署方式见 [CLB 部署手册](docs/deploy-clb.md)：在 `.env` 中把 `ADAPTER_BIND_IP` 设为 CLB 后端绑定的节点内网 IP。把本项目文件放到 Sentry 所在的 Linux 宿主机，例如 `/opt/sentry-adapter`。宿主机需能运行 `docker compose` 和 GNU Make；Docker 构建镜像时会在构建容器内安装 Go，宿主机无需另装 Go。

```bash
cd /opt/sentry-adapter
docker compose version
make --version
cp .env.example .env
cp config/credentials.env.example config/credentials.env
install -d -m 0700 secrets
```

编辑 `.env`：填入目标 `SENTRY_PROJECT` slug、Sentry 地址/组织和 Teambition 的租户、操作人、项目、共用场景、自定义字段 ID；CLB 直连时另设置 `ADAPTER_BIND_IP` 为节点内网 IP，不能填 CLB 地址。保持 `TEAMBITION_AUTH_MODE=app_token`、`TEAMBITION_BASE_URL=https://teambition.gwm.cn`、`TEAMBITION_TOKEN_URL=https://teambition.gwm.cn/gateway/appToken`、`TEAMBITION_TASK_PATH=/gateway/v3/task/create`。运行模式由部署命令选择：`make deploy-real` 和 `make deploy-image` 使用真实 Teambition 接口，`make deploy-mock` 才使用模拟结果；不要在 `.env` 中设置 `TEAMBITION_MODE`，已有该行可删除。编辑 `config/credentials.env`，只在部署机填写企业内部应用的 AppID 和 AppSecret。第一版不需要截图相关配置。

在 `secrets/` 下准备四个文件：`db_password`、`database_url`、`sentry_webhook_secret`、`sentry_auth_token`。数据库密码可用下面的命令生成；Sentry 的两个值请从已配置的 Integration 和 API Token 填入文件，勿粘贴到命令参数或版本库。`db` 是本 Compose 的数据库服务名，不是 Sentry 的数据库地址。

```bash
umask 077
openssl rand -hex 24 > secrets/db_password
printf 'postgres://adapter:%s@db:5432/adapter?sslmode=disable' "$(cat secrets/db_password)" > secrets/database_url
# 编辑 secrets/sentry_webhook_secret 和 secrets/sentry_auth_token，写入实际值
chmod 0600 .env config/credentials.env
chmod 0700 secrets
chmod 0644 secrets/db_password secrets/database_url secrets/sentry_webhook_secret secrets/sentry_auth_token
```

`secrets/` 目录的 `0700` 限制宿主机其他普通用户进入；文件的 `0644` 使 Compose 挂载后的非 root 容器进程可以读取。Compose 对文件来源的 secret 使用 bind mount，不能依靠 Compose 的 `mode`、`uid`、`gid` 选项调整权限。[Docker Compose secrets 文档](https://docs.docker.com/reference/compose-file/services/#secrets)说明了此限制。四个文件、`.env` 和 `config/credentials.env` 均被 Git 忽略。

先从容器网络检查私有 Teambition 网关，然后在**这台宿主机**打镜像、部署已有镜像：

```bash
make teambition-check-docker
make docker-build IMAGE=sentry-adapter:1.0.0
make deploy-image IMAGE=sentry-adapter:1.0.0
make status
```

`make deploy-image` 不重新编译镜像。也可用 `make deploy-real IMAGE=sentry-adapter:1.0.0` 一条命令完成构建和启动。后续改代码时使用新版本标签重新构建、部署；`make logs` 跟踪适配器日志，`make stop` 停止服务并保留数据库卷。真实模式会在启动日志写入 `mode=real` 和 `auth_mode=app_token`；只在处理 Sentry 真实反馈时才调用 Teambition 建卡接口。若在另一台机器打镜像，打包时就使用完整仓库标签，例如 `make docker-build IMAGE=registry.example.com/team/sentry-adapter:1.0.0`，随后用同一 `IMAGE` 执行 `make docker-push`；在部署机执行 `docker pull registry.example.com/team/sentry-adapter:1.0.0` 和 `make deploy-image IMAGE=registry.example.com/team/sentry-adapter:1.0.0`。通过 CLB 部署时，健康检查和从 Sentry 容器到域名的测试命令见 [CLB 部署手册](docs/deploy-clb.md)。

如果另行选择由宿主机上的 HTTPS 反向代理转发，把 `https://sentry-adapter.gwm-adas.com/webhooks/sentry/user-feedback` 代理到 `http://127.0.0.1:8787/webhooks/sentry/user-feedback`，并保留 `ADAPTER_BIND_IP=127.0.0.1`。如果代理运行在 Docker 容器里，它自己的 `127.0.0.1` 不能访问适配器。先找出代理容器所在的现有网络，然后用可选的 `compose.proxy.yaml` 把适配器接入该网络：

```bash
docker ps --format '{{.Names}}'
docker inspect <代理容器名> --format '{{range $name, $_ := .NetworkSettings.Networks}}{{println $name}}{{end}}'
make deploy-image IMAGE=sentry-adapter:1.0.0 SENTRY_PROXY_NETWORK=<代理容器所在网络>
```

此时代理上游使用 `http://sentry-adapter:8787`，后续执行 `make deploy-real` 或 `make deploy-image` 时继续传入同一个 `SENTRY_PROXY_NETWORK`。外部网络必须事先存在；`compose.proxy.yaml` 只让适配器加入，自己的 PostgreSQL 仍留在本项目默认网络。[Docker Compose 跨项目网络说明](https://docs.docker.com/compose/how-tos/networking/#connecting-multiple-compose-projects)提供了这一配置方式。`/health/ready` 只验证适配器与其数据库；部署后仍需用目标 Sentry 项目的一条真实反馈验证 Webhook、Sentry API 和 Teambition 建卡链路。

### 不配置独立 DNS：让 Sentry 从 Docker 内网直连

Sentry 和适配器部署在同一台 Docker 宿主机时，可以让真正发送 Webhook 的 Sentry 容器与适配器加入同一个现有网络，再把 Internal Integration 的 Webhook URL 配成 `http://sentry-adapter:8787/webhooks/sentry/user-feedback`。这里的 `sentry-adapter` 是 Docker 网络别名，不需要企业 DNS 记录，也不需要对外发布 8787 端口。`SENTRY_PROXY_NETWORK` 虽沿用“proxy”变量名，但此处填写的是 **Sentry 发送容器所在的 Docker 网络名**。

先在部署机查看实际容器和网络；从网络的子网中选一个未被占用的 IPv4 地址作为适配器的固定地址。固定地址用于 Sentry 的精确放行规则，不能把下面的占位符原样执行：

```bash
docker ps --format '{{.Names}}'
SENTRY_SENDER='实际发送 Webhook 的 Sentry 容器名'
docker inspect "$SENTRY_SENDER" --format '{{range $name, $_ := .NetworkSettings.Networks}}{{println $name}}{{end}}'
SENTRY_PROXY_NETWORK='从上条输出选出的共享网络名'
docker network inspect "$SENTRY_PROXY_NETWORK" --format '{{range .IPAM.Config}}{{println .Subnet}}{{end}}'
docker network inspect "$SENTRY_PROXY_NETWORK" --format '{{range .Containers}}{{println .Name .IPv4Address}}{{end}}'
SENTRY_ADAPTER_IPV4='该子网内尚未占用的 IPv4 地址'

make deploy-image IMAGE=sentry-adapter:1.0.0 \
  SENTRY_PROXY_NETWORK="$SENTRY_PROXY_NETWORK" \
  SENTRY_ADAPTER_IPV4="$SENTRY_ADAPTER_IPV4"
```

若尚未打镜像，把 `deploy-image` 换成 `deploy-real`。`compose.proxy.yaml` 负责加入现有网络并设置别名，`compose.static-ip.yaml` 设置固定 IP；部署命令会先执行 `docker compose config --quiet` 检查合并后的配置。后续 `make status`、`make logs`、`make stop` 及重新部署时，继续传入相同的两个网络参数。共享网络须有包含所选地址的 IPv4 子网。[Docker 跨项目网络](https://docs.docker.com/compose/how-tos/networking/#connecting-multiple-compose-projects)和[固定 IP 配置](https://docs.docker.com/reference/compose-file/services/#ipv4_address-ipv6_address)说明了这些前提。

Sentry 26.6 默认禁止向 Docker 私有地址发送 Webhook。需在 **Sentry 部署的** `sentry/sentry.conf.py` 中增加精确到适配器地址的规则（替换为上面选定的实际 IP），然后重新创建或重启负责发送 Webhook 的 Sentry 进程，使配置生效：

```python
SENTRY_ALLOWED_IPS = ("<SENTRY_ADAPTER_IPV4>/32",)
```

保留 Sentry 的 `SENTRY_DISALLOWED_IPS` 默认值；只为适配器放行一个地址。Sentry 26.6 的[默认私网限制](https://github.com/getsentry/sentry/blob/26.6.0/src/sentry/conf/server.py#L107-L156)与[允许列表优先级](https://github.com/getsentry/sentry/blob/26.6.0/src/sentry/net/socket.py#L19-L42)是此配置的依据。若 `SENTRY_ENSURE_FQDN` 被手动设为 `True`，单段网络别名可能不能按预期解析，应先检查 Sentry 的实际 DNS 设置。

最后在目标项目的 Sentry Internal Integration 中，把 Webhook URL 改为：

```text
http://sentry-adapter:8787/webhooks/sentry/user-feedback
```

从 Sentry 发送容器的网络命名空间做一次不带签名的测试；收到适配器的 `401 invalid signature` 就说明网络和地址已通，且不会创建作业：

```bash
docker run --rm --network "container:${SENTRY_SENDER}" curlimages/curl:latest -i \
  -H 'Content-Type: application/json' --data '{}' \
  http://sentry-adapter:8787/webhooks/sentry/user-feedback
```

这条 curl 不会读取 Sentry 进程的 `SENTRY_ALLOWED_IPS` 配置；还须从目标 Sentry 项目发送一条真实用户反馈，核对 Webhook 是否投递及 Teambition 是否建卡。`SENTRY_BASE_URL` 仍保留用户可访问的 `https://sentry.gwm-adas.com`，因为适配器用它调用 Sentry API，并生成 Teambition 备注中的反馈链接。若 Sentry 直接运行在宿主机而非容器中，可使用现有的 `http://127.0.0.1:8787/webhooks/sentry/user-feedback` 宿主机映射，并在 Sentry 中只放行 `127.0.0.1/32`。

### 分段检查网络路径

Sentry 的 Webhook 发送容器必须能够访问实际配置的 Webhook URL；适配器容器还必须能够访问 `SENTRY_BASE_URL` 和私有 Teambition 网关。如果继续使用 `https://sentry-adapter.gwm-adas.com`，同机部署也可能遇到域名解析到宿主机公网地址后无法回流的问题。下面的临时 curl 容器共享目标容器的网络命名空间，不要求精简的适配器运行镜像内安装 curl：

```bash
# 在部署机执行；选实际负责发送 Webhook 的 Sentry 容器名
SENTRY_SENDER='填入实际发送Webhook的Sentry容器名'
docker run --rm --network "container:${SENTRY_SENDER}" curlimages/curl:latest -i \
  -H 'Content-Type: application/json' --data '{}' \
  https://sentry-adapter.gwm-adas.com/webhooks/sentry/user-feedback

ADAPTER_ID="$(docker compose -f compose.yaml ps -q adapter)"
docker run --rm --network "container:${ADAPTER_ID}" curlimages/curl:latest -sS \
  -o /dev/null -w 'Sentry HTTP=%{http_code}\n' https://sentry.gwm-adas.com/api/0/
make teambition-check-docker
```

第一条未签名 Webhook 请求预期返回适配器的 `401 invalid signature`，只用于验证 Sentry 容器经 DNS、TLS 和反向代理到达适配器，不会创建作业。第二条的地址对应示例 `.env` 的 `SENTRY_BASE_URL`；如果改了配置，请同步替换。该请求不带 Sentry Token，收到 HTTP 响应只能证明网络路径存在；真实反馈才能验证 Token、Issue/Event API 和字段。Teambition 探针只验证 `/gateway/appToken`，不调用建卡接口。`SENTRY_BASE_URL` 同时用于 Sentry API 请求和 Teambition 备注中的反馈链接，不要为了容器内连通性直接改成用户无法访问的内部 HTTP 地址；需要让原 HTTPS 域名从容器内可达，或另行拆分 API 地址和展示地址。

用户已在可访问私有网关的环境中成功调用 `/gateway/appToken` 和 `/gateway/v3/task/create`。本机当前请求私有 `/gateway/appToken` 仍返回 403，因此这里的 Go 测试验证的是请求格式和响应处理，尚未在本机创建真实任务。此前公共 `POST https://open.teambition.com/api/appToken` 返回 HTTP 200，但公共 token 不能替代私有环境的联调结论。官方 Go SDK 的旧响应模型把 `appToken` 和 `expire` 放在 `result` 下，客户端兼容顶层与嵌套两种结构。

`SENTRY_ATTACHMENT_REDIRECT_HOSTS` 目前不参与第一版业务链路；只有后续启用截图下载时才需要配置。

## 作业状态与排障

`pending/retry → processing → creating → done` 是成功路径。取 token 发生在 `processing`，任务创建发生在 `creating`。非目标反馈变为 `ignored`；必需字段不足变为 `needs_review`；建卡结果不确定变为 `uncertain`。`uncertain` 必须先在 Teambition 核对是否已有对应 Sentry 反馈链接的任务，再人工处理。重启时 `creating` 的过期租约也会转为 `uncertain`。

可从 PostgreSQL 查看脱敏的处理状态：

```sql
SELECT id, issue_id, status, task_id, attempts, last_error
FROM feedback_jobs ORDER BY id DESC LIMIT 20;
```

上线前还必须用当前 `SENTRY_PROJECT` 对应的真实反馈验证 Webhook 是否实际投递，以及 Sentry 26.6 的 Event JSON 和反馈链接。若目标版本没有发送 FEEDBACK 类 `issue.created`，需要设计其他触发方式；当前版本尚未实现轮询。

## 构建镜像

```bash
make docker-build IMAGE=sentry-adapter:1.0.2
make stop
make deploy-image IMAGE=sentry-adapter:1.0.2
make status
make logs
```

## 官方接口依据

- [Sentry Webhook 签名与投递](https://docs.sentry.io/integrations/integration-platform/webhooks/)
- [Issue Webhook 与 FEEDBACK 类别](https://docs.sentry.io/integrations/integration-platform/webhooks/issues/)
- [Sentry Issue Event](https://docs.sentry.io/api/events/retrieve-an-issue-event/)
- [Teambition 官方 Go SDK 的 appToken 接口](https://github.com/teambition/openapi-sdk-golang/blob/master/api_app.go)、[自签应用 JWT](https://open.teambition.com/docs/documents/5db8f7e77baeb50014957fc1)、[创建任务](https://open.teambition.com/docs/apis/6321c6d1912d20d3b5a4a514)。
