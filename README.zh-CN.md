<div align="center">
  <img src="./logo.png" width="128" height="128" alt="QwenCloud Logo" />
  <h1>QwenCloud (Token Plan)</h1>
  <p><strong>面向 CLIProxyAPI v8 的原生 QwenCloud 个人 Token Plan 与按量付费提供商插件</strong></p>
  <p>OAuth 风格本地登录、自动识别 OpenAI 兼容网关、实时 Token Plan 模型发现与 Quota Management 配额管理——零外部 Go 依赖。</p>

  <p>
    <a href="https://github.com/girayk/cpa-qwen-code/releases"><img src="https://img.shields.io/github/v/release/girayk/cpa-qwen-code?style=flat-square&color=fbbf24" alt="Release" /></a>
    <a href="./LICENSE"><img src="https://img.shields.io/badge/license-MIT-a78bfa?style=flat-square" alt="License: MIT" /></a>
    <img src="https://img.shields.io/badge/CLIProxyAPI-v8%20native-0f172a?style=flat-square" alt="CLIProxyAPI v8" />
    <img src="https://img.shields.io/badge/platforms-macOS%20%7C%20Linux%20%7C%20Windows%20(amd64%20%2F%20arm64)-334155?style=flat-square" alt="Platforms" />
  </p>

  <p>
    <a href="./README.md">English</a> · <strong>简体中文</strong>
  </p>
  <p>
    <a href="#核心特性">核心特性</a> ·
    <a href="#工作原理">工作原理</a> ·
    <a href="#安装方式">安装方式</a> ·
    <a href="#登录与绑定">登录与绑定</a> ·
    <a href="#配置说明">配置说明</a> ·
    <a href="#配套插件套件">配套插件</a>
  </p>
</div>

---

将 [QwenCloud](https://www.qwencloud.com/)（`qwencloud.com`）原生接入 **CLIProxyAPI v8**，无需手动编写 `openai-compatibility` YAML 配置。插件会在 **Login Providers** 中显示为 **QwenCloud (Token Plan)**（`qwencloud`），像普通 OAuth 提供商一样管理凭据（支持多账号负载均衡与故障转移），并在 **Quota Management** 中直接展示个人 Token Plan 的真实剩余额度与重置时间。

> **说明：** 在 QwenCloud 上，API Key（`sk-sp-*` / `sk-*`）**仅用于模型推理**，而官方 CLI 的 OAuth 2.0 设备流（`t.qwencloud.com`）**仅用于控制面与配额查询**（且不提供 refresh token）。本插件将两者合并在同一个凭据中：推理调用始终通过 API Key 稳定运行，可选的 OAuth 授权用于实时配额查询。

## 核心特性

| 能力 | 说明 |
| :--- | :--- |
| **OAuth 风格两步登录** | 点击 **Login Providers → QwenCloud (Token Plan)** 即启动仅监听本机回环（`127.0.0.1:0`）的临时登录页，带随机 `state` 校验与 10 分钟超时自动关闭。 |
| **自动识别网关地址** | 根据 API Key 前缀自动配置正确的 OpenAI 兼容端点：`sk-sp-*` 自动路由至 `token-plan.ap-southeast-1.maas.aliyuncs.com`，`sk-*` / `sk-ws-*` 自动路由至 `dashscope-intl.aliyuncs.com`。 |
| **实时模型目录发现** | 调用 QwenCloud `listTokenPlanModels` 接口（无需鉴权，缓存 15 分钟，内置离线回退列表），自动筛选并暴露文本生成（`TG`）对话模型，保留视觉理解（`VU`）与推理（`Reasoning`）能力标记。 |
| **流式与非流式执行器** | 以 `chat-completions` 协议接入，CLIProxyAPI 自动完成 OpenAI、Anthropic Messages、Gemini 与 Responses 客户端的协议转换。支持 SSE 流式输出、整数 `temperature` 规范化（`1` → `1.0`）、响应 `model` 规范化以及 401/403/404/429 冷却映射。 |
| **原生配额管理集成** | 通过 `cli.qwencloud.com`（`GenerateCLIAccessToken`）与 `ap-southeast-1-cs-data.qwencloud.com`（内置令牌缓存与偶发 `302` 重试）展示个人 Token Plan 档位（`Lite` / `Essential` / `Standard` / `Pro`）、剩余天数、5 小时 / 每周 / 每月剩余比例、积分数量与重置时间。 |
| **凭据原地更新** | 凭据文件名基于 API Key 的短 SHA-256 哈希生成（`qwencloud-<hash>.json`）。使用同一 API Key 重新登录并绑定 OAuth 时会原地更新，不会产生重复凭据。 |
| **零外部依赖** | 仅使用 Go 标准库构建，直接对接 CLIProxyAPI v8 C ABI（`c-shared`）。 |

---

## 工作原理

```mermaid
flowchart TD
    UI["管理界面 → Login Providers → QwenCloud"] --> LS["临时 127.0.0.1 登录页（state 校验）"]
    LS -->|"步骤 1：API Key (sk-sp- / sk-)"| SAVE["保存 qwencloud-&lt;hash&gt;.json"]
    LS -.->|"步骤 2（可选）：绑定账号"| OAUTH["t.qwencloud.com OAuth 2.0 设备流（PKCE）"]
    OAUTH -.->|"Access Token"| SAVE
    SAVE -->|"推理请求"| INF["OpenAI 兼容网关\n(token-plan / dashscope-intl)"]
    SAVE -->|"刷新配额"| EX["cli.qwencloud.com → GenerateCLIAccessToken"]
    EX --> CSD["ap-southeast-1-cs-data.qwencloud.com\n(subscription · quota-config · usage)"]
    CSD --> QM["CLIProxyAPI Quota Management"]
```

### 自动端点映射

| Key 前缀 | 识别类型 | 默认端点 |
| :--- | :--- | :--- |
| `sk-sp-*` | Token Plan | `https://token-plan.ap-southeast-1.maas.aliyuncs.com/compatible-mode/v1/chat/completions` |
| `sk-*`、`sk-ws-*` | 按量付费（Pay-as-you-go） | `https://dashscope-intl.aliyuncs.com/compatible-mode/v1/chat/completions` |

---

## 安装方式

### 环境要求
- **CLIProxyAPI v8+**（需开启 `plugins.enabled: true`）
- 源码编译需 **Go 1.24+** 及 CGO 工具链（`clang` / `gcc`）

### 方式一：下载预编译二进制
前往 [Releases](https://github.com/girayk/cpa-qwen-code/releases) 下载对应系统与架构的压缩包（已提供全部 6 个平台及 `checksums.txt`：`darwin`、`linux`、`windows` × `amd64`、`arm64`），解压后放入：

```text
~/.cli-proxy-api/plugins/<GOOS>/<GOARCH>/
```

例如 Apple Silicon macOS：
```text
~/.cli-proxy-api/plugins/darwin/arm64/qwencloud-v1.0.0.dylib
```

### 方式二：源码编译安装

```bash
git clone https://github.com/girayk/cpa-qwen-code.git
cd cpa-qwen-code
make install-local
```

### 在 `~/.cli-proxy-api/config.yaml` 中启用

```yaml
plugins:
  enabled: true
  dir: "~/.cli-proxy-api/plugins"
  configs:
    qwencloud:
      enabled: true
      priority: 10
      region: "ap-southeast-1"
```

重启 CLIProxyAPI（macOS 示例：`brew services restart cliproxyapi`）。

---

## 登录与绑定

1. 打开 **CLIProxyAPI 管理界面** → **Login Providers** → **QwenCloud (Token Plan)**。
2. **步骤 1（必填）：** 粘贴来自 [home.qwencloud.com/api-keys](https://home.qwencloud.com/api-keys) 的 API Key。页面会自动识别 **Token Plan**（`sk-sp-`）或 **Pay-as-you-go**（`sk-`），也可按需填写自定义标签或覆盖 Base URL。
3. **步骤 2（可选，用于 Quota Management）：** 点击 **Connect QwenCloud Account (for Quota)** 并在新打开的 QwenCloud 页面中确认授权。切回后按钮会变为 **Connected ✓**（即便立刻点击 **Save & Finish**，后端也会在保存前执行一次同步轮询）。
4. 点击 **Save & Finish**，凭据与模型列表将自动注册到 CLIProxyAPI。

### 重新绑定配额 OAuth
由于 QwenCloud CLI 设备流不提供 refresh token，OAuth `access_token` 最终会过期。**过期后 API 推理仍会通过 API Key 正常继续。** 若需恢复配额查询，只需再次打开 **Login Providers → QwenCloud (Token Plan)**，粘贴**同一个 API Key**，重新点击 **Connect QwenCloud Account (for Quota)** 并保存即可原地更新 `qwencloud-<hash>.json`。

---

## 配置说明

| 字段 | 说明 | 默认值 |
| :--- | :--- | :--- |
| `enabled` | 启用或禁用插件 | `true` |
| `priority` | CLIProxyAPI 中的插件优先级 | `10` |
| `model_prefix` | 可选的模型名前缀（例如 `qwencloud` → `qwencloud/qwen4-max`） | `""` |
| `base_url` | 可选的上游 Base URL 覆盖（留空则按 Key 前缀自动选择） | `""` |
| `region` | 控制面与配额查询使用的 QwenCloud 区域 | `"ap-southeast-1"` |

> **适用范围：** 提供商 ID 为 `qwencloud`（与旧版 `qwen` / `chat.qwen.ai` 区分，避免冲突）。配额解析面向**个人版（Personal）** Token Plan。控制面与配额接口复用了官方开源 [QwenCloud/qwencloud-cli](https://github.com/QwenCloud/qwencloud-cli) 的内部协议。

---

## 开发与测试

```bash
make test          # 运行 go vet 与单元测试
make build         # 编译动态库至 dist/
make install-local # 编译并安装到 ~/.cli-proxy-api/plugins/<GOOS>/<GOARCH>/
make clean         # 清理构建产物
```

---

## 配套插件套件

| 插件 | 定位 | 仓库 |
| :--- | :--- | :--- |
| **Smart Auto Router** | 质量优先多家族智能路由、熔断冷却与指标监控 | [cpa-plugin-smart-auto-router](https://github.com/girayk/cpa-plugin-smart-auto-router) |
| **LLM Council** | Karpathy 风格三阶段多模型委员会、辩论角色与预设 | [cpa-plugin-llm-council](https://github.com/girayk/cpa-plugin-llm-council) |
| **MCP Bridge** | 原生 Streamable HTTP MCP 服务端、回退对比与跨端交接 | [cpa-plugin-mcp](https://github.com/girayk/cpa-plugin-mcp) |
| **QwenCloud (Token Plan)** *（当前仓库）* | 原生 QwenCloud Token Plan 提供商、实时模型目录与配额管理 | [cpa-qwen-code](https://github.com/girayk/cpa-qwen-code) |

## 开源协议

基于 [MIT License](./LICENSE) 开源。
