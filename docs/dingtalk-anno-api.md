# 智驾小助手 /anno 接入文档

智驾小助手后端负责识别群命令、校验群和用户权限、调用接口、将结果回复到原群。sentry-adapter 负责查询和分析，完成后一次性返回 JSON。小助手只需读取 `reply`，无需解析 AgentOS 事件流、轮询任务或配置额外的群机器人 webhook。

## 1. 配置调用

| 项目 | 配置 |
| --- | --- |
| HTTP 方法和路径 | `POST /api/v1/anno/analyze` |
| 服务地址 | 现有适配器域名为 `https://sentry-adapter.gwm-adas.com`，新路由启用后按第 4 节验证 |
| 请求头 | `Content-Type: application/json` |
| 请求体 | UTF-8 JSON，最多 16 KiB，必填字符串 `content` |
| 超时 | 服务端最多等待 12 分钟，建议客户端总超时、网关读取和空闲超时至少 780 秒 |

小助手无需配置接口密钥，也无需持有 Sentry 或 AgentOS 的凭据。请在小助手侧校验群和用户权限，建议在网关仅允许小助手后端访问此路径。

## 2. 从群消息到回复

用户输入示例

> @智驾小助手 /anno 预发环境，腾讯云，Driving_Lidar_seg，数据集ID：181238-abc，卡在质检后自动检查中，接口提示请求超时。

1. 收到被 @ 的消息后，校验调用权限，识别独立命令 `/anno`，保留原群会话标识。若消息重复投递，建议按消息 ID 去重。同一问题每次请求都会启动一次新分析。
2. 取命令后的原文作为 `content`，用 JSON 序列化器生成请求体。无需自行拆分环境、云或数据集。一次询问一个数据集。若正文为空，直接提示“请在 /anno 后描述问题，建议附环境、数据集 ID 和发生时间”。
3. 保持 HTTP 请求直到收到最终结果。若小助手的收消息回调有更短的时限，可先确认收到消息，再由小助手后台处理同一次同步调用，完成后按原群会话标识回发。
4. 收到 HTTP 200 后，解析 JSON，将 `reply` **作为 Markdown 发送一次**。保留段落间的两个换行符（`\n\n`），避免合并空白、再次转义或二次改写。“信息不足”和“分析失败”都要转发。若缺少有效的 `reply`、收到非 200 或连接中断，按第 3 节处理。

调用示例（Bash）

```bash
ADAPTER_URL=https://sentry-adapter.gwm-adas.com
curl -sS -i --connect-timeout 5 --max-time 780 \
  -H 'Content-Type: application/json' \
  --data '{"content":"预发环境，腾讯云，Driving_Lidar_seg，数据集ID：181238-abc，卡在质检后自动检查中，接口提示请求超时。"}' \
  "${ADAPTER_URL}/api/v1/anno/analyze"
```

`reply` 的问题分析一般用 2 到 3 句话说明出错环节、判断依据和仍需核实的原因，最多展示 160 字。保留加粗标题、空行和最多三条编号建议。已支持 Markdown 且原样转发的小助手无需改动。自定义卡片仍可读取纯文本 `analysis` 和首条建议 `next_step`，并用 `category` 和 `analysis_basis` 展示问题方向和依据。以下五种结果都返回 HTTP 200，示例为模拟数据。

| analysis_basis | 如何展示 |
| --- | --- |
| `sentry` | 已核对相关 Sentry 事件，可展示链接。事件相关性不等于根因已确定 |
| `code` | 参考源码，现场待核实。AgentOS 提供了相关代码位置，无可靠 Sentry 事件。低置信度（30/100），无链接 |
| `description` | 仅依据用户描述的初判。包括业务现象跳过检索、查询不可用、未匹配或核验不通过。低置信度，无链接 |
| `insufficient` | 无法确定排查方向，显示追问。未知置信度，无链接 |
| `failed` | 本次分析失败，直接显示 `reply`。不要展示分类、分数或链接 |

**接口报错，匹配到 Sentry 事件**

```json
{
  "analysis_status": "部分完成",
  "analysis_basis": "sentry",
  "category": "平台或接口",
  "analysis": "自动检查请求超时，页面在等待期限内没有收到结果。服务端可能仍在执行，也可能已经完成但结果没有回传，仅凭超时提示无法确认任务是否失败。",
  "confidence": "中",
  "confidence_score": 60,
  "sentry_url": "https://sentry.example.org/organizations/sentry/issues/42/",
  "next_step": "核对该时段的自动检查服务日志。",
  "reply": "🔍 **问题类型：平台或接口**\n\n**问题分析**\n\n自动检查请求超时，页面在等待期限内没有收到结果。服务端可能仍在执行，也可能已经完成但结果没有回传，仅凭超时提示无法确认任务是否失败。\n\n**置信度：** 中（60/100）\n\n**建议排查**\n\n1. 核对该时段的自动检查服务日志。\n\n[查看 Sentry 异常](https://sentry.example.org/organizations/sentry/issues/42/)"
}
```

**结算失败，根据描述初判**

> 火山云，生产环境，PSD_3D，数据集ID：PSD_3D_20261221155440013_1，标注结算和扣罚已经配置，但结算状态显示结算失败，辛苦看下什么问题

```json
{
  "analysis_status": "部分完成",
  "analysis_basis": "description",
  "category": "业务结算",
  "analysis": "结算和扣罚规则已经配置，但还不能确定本批次是否满足生效条件。若规则已匹配，结算明细缺少必填字段也可能导致失败，需看首条失败明细才能区分。",
  "confidence": "低",
  "confidence_score": 30,
  "next_step": "查看首条失败明细。",
  "reply": "🔍 **初判方向：业务结算**（仅依据描述）\n\n**问题分析**\n\n结算和扣罚规则已经配置，但还不能确定本批次是否满足生效条件。若规则已匹配，结算明细缺少必填字段也可能导致失败，需看首条失败明细才能区分。\n\n**置信度：** 低（30/100）\n\n**建议排查**\n\n1. 查看首条失败明细。\n\n2. 若未匹配规则，核对生效时间和适用品类。\n\n3. 若缺少字段，核对结算数据。"
}
```

**只有数据集编号，缺少具体现象**

```json
{
  "analysis_status": "信息不足",
  "analysis_basis": "insufficient",
  "category": "无法判定",
  "analysis": "现有线索还不足以判断问题方向。",
  "confidence": "未知",
  "confidence_score": null,
  "next_step": "请补充出错前的操作、页面状态或具体报错。",
  "reply": "🔍 **信息不足**\n\n**请补充**\n\n请补充出错前的操作、页面状态或具体报错。"
}
```

如需自定义消息卡片，`analysis_status` 可为“分析完成”“部分完成”“信息不足”。`confidence_score` 表示证据强度，低、中、高分别为 30、60、90，未知为 `null`。`sentry_url` 和 `next_step` 可能缺省，缺省时隐藏对应行。仅向具备权限的群展示结果。

## 3. 错误处理

**分析失败也有群回复。** 请求进入分析后，如果 AgentOS 调用失败、报告无法解析、Sentry 核验请求失败或适配器等待超时，连接仍可写时接口返回 HTTP 200。用 `analysis_status` 判断分析是否成功。原来依赖 502、504 统计分析失败的调用方应同时统计 `analysis_status=分析失败`。

```json
{
  "analysis_status": "分析失败",
  "analysis_basis": "failed",
  "category": "",
  "analysis": "智能分析服务暂时无法给出结果，请稍后重试。若多次出现，请联系平台管理员。",
  "confidence": "未知",
  "confidence_score": null,
  "reply": "⚠️ **本次问题分析未完成**\n\n智能分析服务暂时无法给出结果，请稍后重试。若多次出现，请联系平台管理员。"
}
```

输入错误、限流等仍返回非 200，适配器生成的错误 JSON 同时含 `error` 和 `reply`。如果网关先断开、响应无法解析或缺少有效的 `reply`，由小助手在原群发送一次“本次问题分析未完成，请稍后重试。”避免向群里透传网关页面或内部报错。

| HTTP 状态 | 小助手处理建议 |
| --- | --- |
| 400、413 | 提示补充正文、每次只查一个数据集或缩短消息 |
| 404、405、415 | 提示服务暂不可用，由开发人员核对路由、POST 方法和请求类型 |
| 429 | 提示当前分析请求较多，稍后再试。每个适配器实例最多同时处理 8 个请求 |
| 500、502、504 或网络中断 | 提示分析未完成，稍后再试。避免直接自动重发，防止重复分析 |

## 4. 联调验收

适配器维护方先部署含新路由的版本，设置 `ANNO_ENABLED=true`，向小助手后端放通网关路径并发布[AgentOS 群排障提示词](agentos-anno-prompt.md)。默认仅查询预发项目 `anno-pre`。测试生产报错时，确认 `ANNO_ALLOWED_PROJECTS` 包含 `anno-dev`，并使用最近 7 天内发生过异常的真实数据集 ID 和页面报错原文。核对链接指向的具体事件与数据集、品类和报错是否一致。详细配置见 [README](../README.md#钉钉群-anno-同步排障)。

在小助手运行环境执行以下检查。空请求不会启动分析。

```bash
ADAPTER_URL=https://sentry-adapter.gwm-adas.com
curl -i -H 'Content-Type: application/json' --data '{}' \
  "${ADAPTER_URL}/api/v1/anno/analyze"
```

- 空请求应返回 400 和“请在 /anno 后描述问题”，表示路由可达。若返回 404，检查服务版本、`ANNO_ENABLED` 是否开启以及网关是否转发新路径。仅凭 `/health/ready` 返回 200 无法判断新路由是否可用。
- 在测试群用已知有 Sentry 记录的接口异常验证链接、项目和数据集，再用结算失败和仅含数据集编号的提问验证初判与追问。每次只应在原群收到一次回复。
