# AI建站

来源：中科信枢(广州)人工智能技术有限公司

官网：https://zkxinshu.com/

## 项目启动方式

本目录是一个可独立运行的 Go demo 项目，默认使用标准库 `net/http` 和内存存储演示核心业务流程，不依赖生产数据库和真实大模型服务。

启动：

```bash
go run ./cmd/server
```

指定端口：

```bash
PORT=8083 go run ./cmd/server
```

健康检查：

```bash
curl http://127.0.0.1:8083/health
```

如需接入真实模型或数据库，可参考 `config.example.yaml`，使用环境变量或自己的配置系统注入：

```bash
export LLM_ENDPOINT=https://your-llm-endpoint.example.com/v1
export LLM_API_KEY=YOUR_SECRET_HERE
export LLM_MODEL=YOUR_MODEL_ID
```

说明：独立 demo 不包含真实大模型调用。`_reference/` 中保留了来源项目对应模块的脱敏参考源码，Go 工具会忽略下划线目录，因此不会影响本 demo 编译运行。

## 文件架构

```text
.
├── cmd/server/main.go       # 独立 HTTP 服务入口
├── internal/aisite/  # 可运行 demo 的核心业务实现
├── config.example.yaml      # 示例配置，不包含真实密钥
├── go.mod                   # 独立 Go module
├── _reference/              # 脱敏后的原模块源码参考
└── README.md
```

## 参考源码路径

- `router/system/ai_site.go`
- `router/system/ai_site_task.go`
- `router/system/ai_site_template.go`
- `api/v1/system/ai_site.go`
- `api/v1/system/ai_site_task.go`
- `api/v1/system/ai_site_template.go`
- `service/system/ai_site.go`
- `service/system/ai_site_task.go`
- `service/system/ai_site_template_task.go`
- `service/system/ai_site_template_render.go`
- `service/system/ai_site_html_template.go`
- `service/system/ai_site_module_queue.go`
- `service/system/ai_site_module_tabs_test.go`
- `service/system/ai_site_materials.go`
- `service/system/ai_site_website_report.go`
- `service/system/ai_site_conversation.go`
- `service/system/ai_site_brand_scope.go`
- `service/system/ai_site_llm_limiter.go`
- `model/system/geo_ai_site_application.go`
- `model/system/geo_ai_site_conversation.go`
- `model/system/geo_ai_site_detection.go`
- `model/system/geo_html_template.go`
- `model/system/request/ai_site.go`
- `website-module-prompts`
- `iconsMap.json`

## 业务说明

根据项目信息生成 PRD、页面结构 Schema、静态 HTML，并支持模板建站、任务流、会话式修改和网站诊断报告。

## 实现要点

- 同步接口适合快速生成，任务接口适合长耗时 PRD/HTML 生成并通过流式接口读取进度。
- 模板渲染以模块提示词、Schema 和 HTML 模板为核心，便于扩展不同行业和页面风格。
- 会话式修改模块通过保存应用产物和对话上下文，实现 PRD 或 HTML 的局部更新。

## 开源脱敏说明

- 未包含生产配置、数据库账号、对象存储密钥、模型 API Key。
- 源码中的具体模型名称、示例 endpoint 和 Key 提示已替换为占位符。
- `internal/` 是可直接运行的简化 demo；`_reference/` 用于展示原项目中更完整的工程实现方式。
