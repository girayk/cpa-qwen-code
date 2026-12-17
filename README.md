<div align="center">
  <img src="./logo.png" width="128" height="128" alt="QwenCloud Logo" />
  <h1>QwenCloud (Token Plan)</h1>
  <p><strong>Native QwenCloud Personal Token Plan &amp; Pay-as-you-go provider plugin for CLIProxyAPI v8</strong></p>
  <p>OAuth-style local login, automatic OpenAI-compatible gateway detection, live Token Plan model discovery, and real-time Quota Management — zero external Go dependencies.</p>

  <p>
    <a href="https://github.com/girayk/cpa-qwen-code/releases"><img src="https://img.shields.io/github/v/release/girayk/cpa-qwen-code?style=flat-square&color=fbbf24" alt="Release" /></a>
    <a href="./LICENSE"><img src="https://img.shields.io/badge/license-MIT-a78bfa?style=flat-square" alt="License: MIT" /></a>
    <img src="https://img.shields.io/badge/CLIProxyAPI-v8%20native-0f172a?style=flat-square" alt="CLIProxyAPI v8" />
    <img src="https://img.shields.io/badge/platforms-macOS%20%7C%20Linux%20%7C%20Windows%20(amd64%20%2F%20arm64)-334155?style=flat-square" alt="Platforms" />
  </p>

  <p>
    <strong>English</strong> · <a href="./README.zh-CN.md">简体中文</a>
  </p>
  <p>
    <a href="#features">Features</a> ·
    <a href="#how-it-works">How It Works</a> ·
    <a href="#installation">Installation</a> ·
    <a href="#signing-in">Signing In</a> ·
    <a href="#configuration">Configuration</a> ·
    <a href="#companion-suite">Companion Suite</a>
  </p>
</div>

---

Connect [QwenCloud](https://www.qwencloud.com/) (`qwencloud.com`) to **CLIProxyAPI v8** without hand-editing `openai-compatibility` YAML blocks. Appears as **QwenCloud (Token Plan)** (`qwencloud`) under **Login Providers**, manages credentials just like an OAuth provider (including multi-account load balancing and failover), and surfaces real Personal Token Plan credits and reset times inside **Quota Management**.

> **Note:** On QwenCloud, API keys (`sk-sp-*` / `sk-*`) are **inference-only**, while the official CLI OAuth 2.0 device flow (`t.qwencloud.com`) only unlocks **control-plane / quota** endpoints (and does not issue refresh tokens). This plugin combines both into a single credential: inference runs on your API key with zero interruption, and optional OAuth powers live Quota Management.

## Features

| Capability | Details |
| :--- | :--- |
| **OAuth-Style 2-Step Login** | Click **Login Providers → QwenCloud (Token Plan)** to open an ephemeral, loopback-only (`127.0.0.1:0`) login page protected by a random `state` token and 10-minute TTL. |
| **Automatic Gateway Detection** | Inspects the API key prefix and configures the correct OpenAI-compatible endpoint automatically — `sk-sp-*` routes to `token-plan.ap-southeast-1.maas.aliyuncs.com`, while `sk-*` / `sk-ws-*` routes to `dashscope-intl.aliyuncs.com`. |
| **Live Model Catalog Discovery** | Queries QwenCloud's `listTokenPlanModels` API (no auth required, cached 15 minutes, with embedded fallback) and exposes text-generation (`TG`) chat models automatically, preserving vision (`VU`) and reasoning capabilities. |
| **Streaming & Non-Streaming Executor** | Speaks `chat-completions` so CLIProxyAPI translates OpenAI, Anthropic Messages, Gemini, and Responses clients automatically. Handles SSE streaming, integer `temperature` normalization (`1` → `1.0`), response `model` normalization, and 401/403/404/429 cooldown mapping. |
| **Native Quota Management** | Uses `cli.qwencloud.com` (`GenerateCLIAccessToken`) and `ap-southeast-1-cs-data.qwencloud.com` (with transient `302` retry and token caching) to show Personal Token Plan tier (`Lite` / `Essential` / `Standard` / `Pro`), remaining days, 5-hour / weekly / monthly remaining percentages, credit counts, and reset timestamps. |
| **In-Place Credential Updates** | Credential filenames are keyed by a short SHA-256 hash of the API key (`qwencloud-<hash>.json`). Re-logging in with the same API key updates OAuth tokens in place without creating duplicates. |
| **Zero External Dependencies** | Built strictly with the Go standard library targeting the CLIProxyAPI v8 C ABI (`c-shared`). |

---

## How It Works

```mermaid
flowchart TD
    UI["Management UI → Login Providers → QwenCloud"] --> LS["Ephemeral 127.0.0.1 Login Page (state-guarded)"]
    LS -->|"Step 1: API Key (sk-sp- / sk-)"| SAVE["Save qwencloud-&lt;hash&gt;.json"]
    LS -.->|"Step 2 (Optional): Connect Account"| OAUTH["t.qwencloud.com OAuth 2.0 Device Flow (PKCE)"]
    OAUTH -.->|"Access Token"| SAVE
    SAVE -->|"Inference"| INF["OpenAI-Compatible Gateway\n(token-plan / dashscope-intl)"]
    SAVE -->|"Quota Refresh"| EX["cli.qwencloud.com → GenerateCLIAccessToken"]
    EX --> CSD["ap-southeast-1-cs-data.qwencloud.com\n(subscription · quota-config · usage)"]
    CSD --> QM["CLIProxyAPI Quota Management"]
```

### Automatic Endpoint Mapping

| Key Prefix | Detected Tier | Default Endpoint |
| :--- | :--- | :--- |
| `sk-sp-*` | Token Plan | `https://token-plan.ap-southeast-1.maas.aliyuncs.com/compatible-mode/v1/chat/completions` |
| `sk-*`, `sk-ws-*` | Pay-as-you-go | `https://dashscope-intl.aliyuncs.com/compatible-mode/v1/chat/completions` |

---

## Installation

### Prerequisites
- **CLIProxyAPI v8+** with `plugins.enabled: true`
- **Go 1.24+** with CGO enabled (`clang` / `gcc`) when building from source

### Option 1: Prebuilt Release Binary
Download the archive matching your OS and architecture from [Releases](https://github.com/girayk/cpa-qwen-code/releases) (all 6 platforms published with `checksums.txt`: `darwin`, `linux`, `windows` × `amd64`, `arm64`), extract the shared library, and place it into:

```text
~/.cli-proxy-api/plugins/<GOOS>/<GOARCH>/
```

For example on Apple Silicon macOS:
```text
~/.cli-proxy-api/plugins/darwin/arm64/qwencloud-v1.0.0.dylib
```

### Option 2: Build & Install from Source

```bash
git clone https://github.com/girayk/cpa-qwen-code.git
cd cpa-qwen-code
make install-local
```

### Enable in `~/.cli-proxy-api/config.yaml`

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

Restart CLIProxyAPI (e.g. `brew services restart cliproxyapi` on macOS).

---

## Signing In

1. Open **CLIProxyAPI Management UI** → **Login Providers** → **QwenCloud (Token Plan)**.
2. **Step 1 (Required):** Paste your API key from [home.qwencloud.com/api-keys](https://home.qwencloud.com/api-keys). The page automatically detects whether it is a **Token Plan** (`sk-sp-`) or **Pay-as-you-go** (`sk-`) key. Optionally set a custom label or base URL override.
3. **Step 2 (Optional — for Quota Management):** Click **Connect QwenCloud Account (for Quota)** and approve the login in the opened QwenCloud tab. When you return, the button updates to **Connected ✓** (and **Save & Finish** also performs a final synchronous check if clicked immediately).
4. Click **Save & Finish**. Your credential appears in CLIProxyAPI and its models register automatically.

### Reconnecting Quota OAuth
Because QwenCloud's CLI device flow does not expose a refresh token, the OAuth access token will eventually expire. **Your API inference continues working uninterrupted.** To restore quota tracking, open **Login Providers → QwenCloud (Token Plan)**, paste the **same API key**, click **Connect QwenCloud Account (for Quota)**, and save — the existing `qwencloud-<hash>.json` file is updated in place.

---

## Configuration

| Field | Description | Default |
| :--- | :--- | :--- |
| `enabled` | Enable or disable the plugin | `true` |
| `priority` | Plugin load priority in CLIProxyAPI | `10` |
| `model_prefix` | Optional prefix for exposed models (e.g. `qwencloud` → `qwencloud/qwen4-max`) | `""` |
| `base_url` | Optional upstream base URL override (leave empty for automatic prefix-based routing) | `""` |
| `region` | QwenCloud region for control-plane & quota API calls | `"ap-southeast-1"` |

> **Scope note:** Provider ID is `qwencloud` (intentionally separate from legacy `qwen` / `chat.qwen.ai`). Quota parsing targets **Personal** Token Plan subscriptions. Control-plane and quota calls rely on the internal protocol used by the official open-source [QwenCloud/qwencloud-cli](https://github.com/QwenCloud/qwencloud-cli).

---

## Development

```bash
make test          # Run go vet and unit tests
make build         # Compile shared library into dist/
make install-local # Build and install into ~/.cli-proxy-api/plugins/<GOOS>/<GOARCH>/
make clean         # Remove build artifacts
```

---

## Companion Suite

| Plugin | Role | Repository |
| :--- | :--- | :--- |
| **Smart Auto Router** | Quality-first multi-family router, cooldown circuit breaker & metrics | [cpa-plugin-smart-auto-router](https://github.com/girayk/cpa-plugin-smart-auto-router) |
| **LLM Council** | Karpathy-style 3-stage multi-model deliberation, debate roles & presets | [cpa-plugin-llm-council](https://github.com/girayk/cpa-plugin-llm-council) |
| **MCP Bridge** | Native Streamable HTTP MCP server with fallback, compare & session handoffs | [cpa-plugin-mcp](https://github.com/girayk/cpa-plugin-mcp) |
| **QwenCloud (Token Plan)** *(this repo)* | Native QwenCloud Token Plan provider, live model catalog & Quota Management | [cpa-qwen-code](https://github.com/girayk/cpa-qwen-code) |

## License

Licensed under the [MIT License](./LICENSE).
