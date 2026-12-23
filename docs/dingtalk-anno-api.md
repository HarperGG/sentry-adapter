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

> @智驾小助手 /anno 预发环境，腾讯云，Driving_Lidar_seg，数据集ID：181238-abc，卡在质检后自动检查中，不会流转了，辛苦看下什么问题？

1. 收到被 @ 的消息后，校验调用权限，识别独立命令 `/anno`，保留原群会话标识。若消息重复投递，建议按消息 ID 去重。同一问题每次请求都会启动一次新分析。
2. 取命令后的原文作为 `content`，用 JSON 序列化器生成请求体。无需自行拆分环境、云或数据集。一次询问一个数据集。若正文为空，直接提示“请在 /anno 后描述问题，建议附环境、数据集 ID 和发生时间”。
3. 保持 HTTP 请求直到收到最终结果。若小助手的收消息回调有更短的时限，可先确认收到消息，再由小助手后台处理同一次同步调用，完成后按原群会话标识回发。
4. 收到 HTTP 200 后，将 `reply` **作为纯文本发送一次**，保留换行。若状态为“信息不足”，照常发送其中的追问。非 200 按第 3 节处理。

调用示例（Bash）

```bash
ADAPTER_URL=https://sentry-adapter.gwm-adas.com
curl -sS -i --connect-timeout 5 --max-time 780 \
  -H 'Content-Type: application/json' \
  --data '{"content":"预发环境，腾讯云，Driving_Lidar_seg，数据集ID：181238-abc，卡在质检后自动检查中，不会流转了，辛苦看下什么问题？"}' \
  "${ADAPTER_URL}/api/v1/anno/analyze"
```

以下两份响应为模拟数据。第一份展示已匹配到 Sentry 事件时的回复。

```json
{
  "analysis_status": "部分完成",
  "analysis": "自动检查请求超时，尚需确认服务端是否完成处理。",
  "confidence": "中",
  "confidence_score": 60,
  "sentry_url": "https://sentry.example.org/organizations/sentry/issues/42/",
  "next_step": "核对该时段的自动检查服务日志。",
  "reply": "分析：自动检查请求超时，尚需确认服务端是否完成处理。\n置信度：中（60/100）\n下一步：核对该时段的自动检查服务日志。\nSentry：https://sentry.example.org/organizations/sentry/issues/42/"
}
```

第二份展示没有可靠匹配时的回复。此时仍为 HTTP 200。

```json
{
  "analysis_status": "信息不足",
  "analysis": "暂未核实与本次问题匹配的 Sentry 事件，无法判断原因。",
  "confidence": "未知",
  "confidence_score": null,
  "next_step": "请补充首次卡住的时间，尽量精确到分钟。",
  "reply": "分析：暂未核实与本次问题匹配的 Sentry 事件，无法判断原因。\n置信度：未知\n下一步：请补充首次卡住的时间，尽量精确到分钟。"
}
```

如需自定义消息卡片，`analysis_status` 可为“分析完成”“部分完成”“信息不足”。`confidence_score` 表示证据强度，低、中、高分别为 30、60、90，未知为 `null`。`sentry_url` 和 `next_step` 可能缺省，缺省时隐藏对应行。仅向具备权限的群展示结果。

## 3. 错误处理

接口自身的错误响应示例为 `{"error":"分析超时，请稍后重试"}`。网关错误或未注册的路由可能返回普通文本或 HTML。先判断 HTTP 状态码，避免向群里透传网关页面或内部报错。

| HTTP 状态 | 小助手处理建议 |
| --- | --- |
| 400、413 | 提示补充正文、每次只查一个数据集或缩短消息 |
| 404、405、415 | 提示服务暂不可用，由开发人员核对路由、POST 方法和请求类型 |
| 429 | 提示当前分析请求较多，稍后再试。每个适配器实例最多同时处理 8 个请求 |
| 500、502、504 或网络中断 | 提示分析未完成，稍后再试。避免直接自动重发，防止重复分析 |

## 4. 联调验收

适配器维护方先部署含新路由的版本，设置 `ANNO_ENABLED=true`，向小助手后端放通网关路径并发布[AgentOS 群排障提示词](agentos-anno-prompt.md)。默认仅查询预发项目 `anno-pre`。详细配置见 [README](../README.md#钉钉群-anno-同步排障)。

在小助手运行环境执行以下检查。空请求不会启动分析。

```bash
ADAPTER_URL=https://sentry-adapter.gwm-adas.com
curl -i -H 'Content-Type: application/json' --data '{}' \
  "${ADAPTER_URL}/api/v1/anno/analyze"
```

- 空请求应返回 400 和“请在 /anno 后描述问题”，表示路由可达。若返回 404，检查服务版本、`ANNO_ENABLED` 是否开启以及网关是否转发新路径。仅凭 `/health/ready` 返回 200 无法判断新路由是否可用。
- 最后在测试群用一条已有 Sentry 记录的真实预发问题执行 `/anno`，确认只在原群收到一次回复，并核对链接中的项目、事件与数据集。再用一条线索不足的问题验证无链接时的展示。
