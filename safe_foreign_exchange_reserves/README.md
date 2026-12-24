# 国家外汇储备

Go + Colly 抓取外汇管理局栏目、分页和相关详情页，将带有外汇与黄金的 HTML 表格交给 OpenAI-compatible 模型提取，再由 Go 校验月份、原文数值、单位并换算。来源默认 `http://m.safe.gov.cn/safe/whcb/index.html`。


## 要求

- 整理出美元的外汇储备数据
- 整理出黄金的外汇储备数据
- 整理后的数据以jsonl的格式缓存一份到当前目录，用于手动调整后push到indexcharm中

## 开发调试时参数

- icharm-baseurl https://test.icharm.me:3443
- icharm-claw-cid
- icharm-claw-token
- llm-baseurl
- llm-model
- llm-token

## 运行

需要 Go 1.24+；在本目录运行。凭证也可以通过环境变量传入，避免放入命令历史：

```sh
export LLM_BASEURL='https://api.scnet.cn/api/llm/v1'
export LLM_MODEL='GLM-5.3-Flash'
export LLM_TOKEN='你的模型 token'
go run . --dry-run

# 检查或手工修改 reserves.jsonl 后，只补推缓存；不抓取、不调用模型。
export ICHARM_CLAW_CID='管理页面提供的 CID'
export ICHARM_CLAW_TOKEN='你的 Claw token'
go run . --push --icharm-baseurl https://test.icharm.me:3443
```

不传 `--dry-run` / `--push` 时，执行抓取、清洗、缓存、推送完整流程。
`--dry-run --push` 组合会报错。提供 Claw 凭证时立即发送心跳，运行期间每分钟发送一次；不提供平台凭证的独立 dry-run 不发送心跳。

支持全部规范参数：`--icharm-baseurl`（默认 `http://127.0.0.1:8999`）、`--icharm-claw-cid`、`--icharm-claw-token`、`--llm-baseurl`、`--llm-model`、`--llm-token`。
省略 `--llm-baseurl` 时，模型请求使用平台 `/api/v1/claws/{cid}/openai/v1/chat/completions` 和 Claw token；独立模型接口使用自己的 token。两者均须指定模型名。

可选参数：

| 参数 | 默认值 | 作用 |
| --- | --- | --- |
| `--source` | `http://m.safe.gov.cn/safe/whcb/index.html` | 栏目或具体 HTML 表格入口 |
| `--output` | `reserves.jsonl` | 当前工作目录下可手工编辑的 VM JSONL |
| `--cache-dir` | `.safe-cache` | 原始 HTML、阶段状态、推送回执 |
| `--refresh` | `24h` | 页面重新抓取周期；`0` 立即重新验证 |

## 数据与覆盖范围

爬虫跟进栏目分页、官方储备资产详情和 `html` 链接，只访问同域 HTML。模型收到表格 HTML 和展开合并单元格后的坐标；Go 校验原文数字、日期表头、单位及行列对应关系，拒绝无依据的数据。任何页面清洗失败都会保留原文和错误，不将该页面标记为清洗成功，也不自动推送本轮数据。

| 指标 | 单位 |
| --- | --- |
| `safe_foreign_exchange_reserves_usd` | 美元 |
| `safe_gold_reserves_usd` | 黄金储备的美元价值 |
| `safe_gold_reserves_troy_ounces` | 黄金储备的金衡盎司数量 |

亿美元乘以 `1e8`，万美元乘以 `1e4`，万盎司乘以 `1e4`；吨按每金衡盎司 `31.1034768` 克换算。排除 SDR 计价、总计、空白及缺失值，不补齐未公布月份。
每条记录包含 `country=CN`、`unit`、`frequency`、`source_url` 标签。月份用该月 1 日 UTC 的 Unix 毫秒时间戳表示，是统计期标识而非发布日期；HTML 中只有年份的数据标记为 `annual`，使用当年 12 月 1 日 UTC，不冒充月度数据。

目前覆盖可访问的 HTML 表格。2015 年 6 月—2017 年页面仅提供 XLS/XLSX 附件；栏目中的“国家外汇储备规模（1950年—2015年）”只有 DOC/XLSX 附件，不在本实现的 HTML 提取范围内；国际储备与外币流动性模板也不重复提取。完整的附件历史回溯需另行增加附件解析。

## 缓存、修改与恢复

- 本地 JSONL 每行包含 `metric`、`values`、`timestamps`，以及便于阅读的 `dates` 数组，例如 `"dates":["2026-01-01T00:00:00Z"]`。日期使用 UTC，与时间戳逐项对应，仅供展示；修改统计时间请改 `timestamps`，程序下次运行时自动刷新 `dates`。旧格式缓存仍可读取，并会自动补上日期。可直接修改数值再执行 `--push`，保留 `source_url` 标签；推送前完整校验文件，并移除 `dates` 和 `metric.source_url`，仅发送标准 VictoriaMetrics 三个字段；本地 JSONL 保留来源标签。
- `.safe-cache` 保存每个 URL 最近的 HTML、抓取时间、内容哈希、ETag / Last-Modified、清洗状态、失败原因及尝试次数。未到刷新时间复用原文；到期条件请求，无变化不重复调用模型；清洗失败重启后继续处理缓存原文。
- 页面变更后重新清洗，同指标同统计期的新值替换 JSONL 中的旧值（包括手工修改）；其他记录保留。此替换是来源修订，不是过期清理。手工修订建议先备份文件，并直接 `--push`。
- 只有 HTTP `201` 且 `ok=true` 的批次才确认成功。按实际 UTF-8 字节数分批，每批最多 2 MiB；超大单行明确报错，需手工拆分对应样本数组。失败保留回执和错误，下次 `--push` 继续，单次运行不无限重试。
- 确认状态绑定指标、时间戳和行内容；修改后的值会重新推送，已确认且未变化的数据会跳过。平台不保证幂等，接受成功但客户端未收到响应或回执落盘失败时，重试可能重复投递。
- 同一缓存目录及同一输出文件均有进程锁（macOS/Linux）；编辑 JSONL 时应停止爬虫。缓存、JSONL、回执均不自动过期删除，也不进入 Git；只提交代码、测试与依赖文件。确认全部推送且完成备份后可手工清理，删除状态会丢失确认信息并导致重推。

## 验证

```sh
go test -race ./...
go vet ./...
```

测试使用本地假 HTTP 服务，覆盖分页和详情跳转、证据校验与换算、缓存/304、dry-run、补推与手工修改、失败恢复、互斥锁、中文标签的字节分批及部分批次确认；不向真实平台写入数据。

2026-12-22 已使用所列开发模型对 2026 年官方 HTML 表格执行单表 dry-run：得到 1—11 月共 33 条样本（三个指标各 11 条），通过原文校验；未调用真实 collector。真实平台认证和入库仍需接入时验证。
