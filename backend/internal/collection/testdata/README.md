# 测试夹具

| 文件 | 来源 | 许可 |
| --- | --- | --- |
| `openapi31-scalar-galaxy.yaml` | [scalar/scalar](https://github.com/scalar/scalar/blob/main/packages/galaxy/src/documents/3.1.yaml) 的 OpenAPI 3.1 示例文档 | MIT |
| `openapi31-webhook.yaml` | [OAI/learn.openapis.org](https://github.com/OAI/learn.openapis.org/blob/main/examples/v3.1/webhook-example.yaml) 的官方 3.1 webhook 示例 | CC BY 4.0 |
| `encoded-refs.openapi.json` | 真实导出脱敏后的最小样例（中文 schema 名 + percent-encoded `$ref` + multipart） | 本项目 |

前两份保持原样，用来覆盖真实 3.1 文档里的 webhooks、数值 `exclusiveMinimum` 等写法；
`encoded-refs.openapi.json` 是我们自己维护的回归样例。
