# Codex 配置来源与修改

本文对应上游正式版 [Sub2API v0.2.27](https://github.com/Wei-Shaw/sub2api/releases/tag/v0.2.27) 和 sharepatch 修订 15。

## 上游模板与本仓库模板

上游“使用密钥”的 Codex WebSocket 教程位于 [`frontend/src/components/keys/UseKeyModal.vue`](https://github.com/Wei-Shaw/sub2api/blob/v0.2.27/frontend/src/components/keys/UseKeyModal.vue)。上游默认模型为 `gpt-6.1-sol`，可以通过模型目录选择模型及其推理参数，支持远程/本地模型目录和不同认证模式。

本仓库通过 [`scripts/apply-codex-customizations.py`](../scripts/apply-codex-customizations.py) 应用自己的教程模板：[`customizations/codex/frontend/src/sub2apiCodex/codexWebsocketConfig.ts`](../customizations/codex/frontend/src/sub2apiCodex/codexWebsocketConfig.ts)。OpenAI 分组只展示 WebSocket 页签，默认 API Key 认证，启用接口模型发现。当前默认模型是手动指定的 `gpt-6.1-sol`。

当前 API Key 模式生成的配置如下；地址和密钥是占位符，实际由页面提供：

```toml
model_provider = "OpenAI"
model = "gpt-6.1-sol"
review_model = "gpt-6.1-sol"
web_search = "live"
model_context_window = 1000000
model_auto_compact_token_limit = 900000

[sandbox_workspace_write]
network_access = true

[model_providers.OpenAI]
name = "OpenAI"
base_url = "https://你的站点/v1"
wire_api = "responses"
supports_websockets = true
requires_openai_auth = false
experimental_bearer_token = "你的站点 API Key"
http_headers = { "x-openai-actor-authorization" = "local-image-extension" }

[features]
api_key_model_discovery = true
image_generation = true
responses_websockets_v2 = true
goals = true
```

如果手动选择 legacy 认证，模板改为 `requires_openai_auth = true`，另外生成包含 `OPENAI_API_KEY` 的 `auth.json`，不启用 API Key 图片生成功能。API Key 认证代码和图片扩展标记沿用上游的 `frontend/src/utils/codexAuthConfig.ts`。

v0.2.27 移除了旧配置项 `disable_response_storage`、`windows_wsl_setup_acknowledged` 和顶层字符串形式的 `network_access = "enabled"`。沙箱联网采用上面的布尔配置；其含义与用户级配置位置见 [OpenAI 配置参考](https://developers.openai.com/codex/config-reference/)。本仓库的上下文与压缩阈值是自定义值，不代表官方为所有模型指定的默认值。

## 模型目录从哪里来

Codex 从配置的 `base_url` 请求 `/models?client_version=…`，通常即本站的 `/v1/models?client_version=…`。本站根据 API Key 对应分组返回 Codex 模型目录。

- 开启固定模型清单账号时，从管理员选定的账号获取并合并目录。
- 未开启固定账号且分组具有明确的模型配置时，可以由服务端根据配置生成目录。
- 其它情况下，经调度选择账号：OAuth 账号从 ChatGPT 的 `backend-api/codex/models` 获取；API Key 账号从其自定义上游获取，并进行兼容性处理和短时缓存。
- 模型映射、别名、分组清单设置会影响最终向客户端展示的内容。实现入口是上游 `backend/internal/handler/openai_codex_models_handler.go`，获取逻辑在 `backend/internal/service/openai_codex_models_service.go`。

默认模型与动态目录是两份数据：接口更新目录不会自动改写本仓库模板中的 `model`、`review_model` 或上下文阈值。

## 如何修改

| 要修改的内容 | 修改位置 |
|---|---|
| 网页教程和 CC Switch 的默认模型 | 模板顶部的 `CODEX_WEBSOCKET_DEFAULT_MODEL`；两者共用该值 |
| 联网搜索、上下文、自动压缩、WebSocket 和功能开关 | 同一模板的 `buildCodexWebsocketConfig()` |
| 用户看到的模型目录、来源账号和映射 | 管理员页面的分组「Codex 模型清单」、分组模型配置与相关账号的模型映射 |
| 站点地址、API Key | 使用密钥页面传入的数据；地址规范化后补 `/v1` |
| 自己客户端的实际配置 | 本机用户级 `~/.codex/config.toml`；Windows 为 `%USERPROFILE%\.codex\config.toml` |

修改仓库模板后，重新构建并更新前端，之后打开“使用密钥”即可复制新模板。它不会远程改写用户已保存的本地文件；本机配置需要自行更新。更换模型时，上下文和压缩阈值仍沿用模板中的自定义值，需要按目标模型能力单独调整。
