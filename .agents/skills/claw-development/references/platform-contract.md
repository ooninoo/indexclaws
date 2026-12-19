# IndexCharm 平台接口契约

来源：本项目根目录 README.md 的《Claws Standard / 爬虫规范 v1》。本文保留实现所需的接口约束；目标项目提供更新规范时先核对差异。

## 认证与心跳

`{base}` 为 `--icharm-baseurl`，默认 `http://127.0.0.1:8999`；`{cid}` 必须是管理页面提供的 CID，不是数据库自增 ID。

平台心跳、collector、LLM 代理均携带：

```http
Authorization: Bearer <claw-token>
```

Claw 运行时每分钟调用 `POST {base}/api/v1/claws/{cid}/heartbeat`，无需请求正文。成功为 HTTP `200`，响应 `{"ok":true}`。

## 数据推送

调用 `POST {base}/api/v1/claws/{cid}/collector`，使用 `Content-Type: application/json`，正文为原始 VictoriaMetrics JSON Lines。每个非空行一个时间序列对象，不使用 JSON 数组或额外包装：

```json
{"metric":{"__name__":"cpu_usage","host":"node1","cpu":"0"},"values":[45.6,46.7],"timestamps":[1765850000000,1765850010000]}
{"metric":{"__name__":"memory_usage","host":"node1"},"values":[80.5],"timestamps":[1765850000000]}
```

必须在序列化及分批时满足：

- 每个对象只包含 `metric`、`values`、`timestamps`。
- `metric` 是标签对象，所有标签值均为字符串。
- `__name__` 必填，值匹配 `^[a-zA-Z_:][a-zA-Z0-9_:]*$`。
- 标签名匹配 `^[a-zA-Z_][a-zA-Z0-9_]*$`。
- 每个标签值最多 4096 字节，每条时间序列最多 100 个标签，包含 `__name__`。
- `values` 是有限数值数组，不接受 NaN 或 Infinity。
- `timestamps` 是非负 Unix 毫秒整数数组。
- 两个数组均非空、长度一致；相同下标对应同一个样本。
- 每个请求至少包含一条非空数据行。
- 整个请求体最多 2 MiB，即 **2,097,152 字节，包含换行**。按最终发送的 UTF-8 正文字节数计算，不能用字符数代替。超出时由 Claw 分批；单条序列过大时可按对应样本拆成合法对象，或明确报告无法提交，不能截断 JSON 或丢失样本。

成功为 HTTP `201`，响应 `{"ok":true}`；收到成功响应后才标记该批次为已推送。

## 心跳与 collector 错误

错误响应为 `{"error":"原因"}`。以下约定不适用于 LLM 代理错误：

| 状态码 | 含义 |
| --- | --- |
| `400` | collector 格式或字段无效、正文超过 2 MiB，或正文读取失败；当前超限返回 400，不是 413 |
| `401` | Bearer token 缺失或无效、CID 不存在，或 Claw 已停用 |
| `500` | 认证过程中数据库操作失败 |
| `502` | collector 写入 VictoriaMetrics 失败 |

保留失败原因；格式或认证问题需修正，不要盲目无限重试。对于可重试失败，保留待推送缓存并记录重试次数。

## OpenAI 兼容模型接口

开发阶段通过 `--llm-baseurl`、`--llm-model`、`--llm-token` 指定模型接口。接入平台后：

- Base URL：`{base}/api/v1/claws/{cid}/openai/v1`。
- API Key：该 Claw 创建或重置时得到的 token。
- `GET /models`：无请求体，不访问上游，不产生用量记录。
- `POST /chat/completions`：支持普通 JSON 和 SSE 流式响应，`model` 使用上游模型名。

不要从 OpenAI 兼容这一表述推断平台支持其他未声明接口，也不要将上述心跳与 collector 错误表套用于模型代理。
