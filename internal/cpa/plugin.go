// Package cpa implements the CLIProxyAPI v8 plugin for QwenCloud (Token Plan).
package cpa

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/girayk/cpa-qwen-code/internal/pluginabi"
	"github.com/girayk/cpa-qwen-code/internal/pluginapi"
	"github.com/girayk/cpa-qwen-code/internal/qwencloud"
)

// Version is overridden at build time via -ldflags.
var Version = "1.0.0"

// HostCallFunc invokes a CLIProxyAPI host callback across the C ABI.
type HostCallFunc func(method string, payload []byte) ([]byte, error)

type rpcRegistration struct {
	SchemaVersion uint32             `json:"schema_version"`
	Metadata      pluginapi.Metadata `json:"metadata"`
	Capabilities  rpcCapabilities    `json:"capabilities"`
}

type rpcCapabilities struct {
	ModelProvider         bool                         `json:"model_provider"`
	AuthProvider          bool                         `json:"auth_provider"`
	Executor              bool                         `json:"executor"`
	ExecutorModelScope    pluginapi.ExecutorModelScope `json:"executor_model_scope,omitempty"`
	ExecutorInputFormats  []string                     `json:"executor_input_formats,omitempty"`
	ExecutorOutputFormats []string                     `json:"executor_output_formats,omitempty"`
	ManagementAPI         bool                         `json:"management_api"`
	QuotaProvider         bool                         `json:"quota_provider"`
}

type rpcIdentifierResponse struct {
	Identifier          string                        `json:"identifier"`
	Identifiers         []string                      `json:"identifiers,omitempty"`
	CredentialProviders []string                      `json:"credential_providers,omitempty"`
	Entries             []pluginapi.AuthProviderEntry `json:"entries,omitempty"`
}

type Plugin struct {
	mu       sync.RWMutex
	ctx      context.Context
	cancel   context.CancelFunc
	config   PluginConfig
	hostCall HostCallFunc
	qwen     *qwencloud.Client

	execClient   *http.Client
	streamClient *http.Client

	loginMu sync.Mutex
	logins  map[string]*loginSession

	modelsMu      sync.Mutex
	modelsCache   []qwencloud.TokenPlanModel
	modelsExpires time.Time
}

func NewPlugin(hostCall HostCallFunc) *Plugin {
	ctx, cancel := context.WithCancel(context.Background())
	return &Plugin{
		ctx:          ctx,
		cancel:       cancel,
		config:       DefaultPluginConfig(),
		hostCall:     hostCall,
		qwen:         qwencloud.NewClient(),
		execClient:   &http.Client{Timeout: 5 * time.Minute},
		streamClient: &http.Client{},
		logins:       make(map[string]*loginSession),
	}
}

func (p *Plugin) SetHostCall(fn HostCallFunc) {
	p.mu.Lock()
	p.hostCall = fn
	p.mu.Unlock()
}

func (p *Plugin) Config() PluginConfig {
	p.mu.RLock()
	cfg := p.config
	p.mu.RUnlock()
	return cfg
}

func (p *Plugin) qwenClient() *qwencloud.Client {
	p.mu.RLock()
	c := p.qwen
	p.mu.RUnlock()
	return c
}

func (p *Plugin) execHTTPClient(stream bool) *http.Client {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if stream {
		return p.streamClient
	}
	return p.execClient
}

func (p *Plugin) callHost(method string, req any) ([]byte, error) {
	p.mu.RLock()
	fn := p.hostCall
	p.mu.RUnlock()
	if fn == nil {
		return nil, errors.New("hostCall is nil")
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	return fn(method, payload)
}

func (p *Plugin) emitStreamChunk(streamID string, payload []byte) error {
	_, err := p.callHost(pluginabi.MethodHostStreamEmit, map[string]any{
		"stream_id": streamID,
		"payload":   payload,
	})
	return err
}

func (p *Plugin) closeStream(streamID string, streamErr error) error {
	req := map[string]any{"stream_id": streamID}
	if streamErr != nil {
		req["error"] = streamErr.Error()
		var detail *pluginabi.Error
		if errors.As(streamErr, &detail) && detail != nil {
			req["error_detail"] = detail
		}
	}
	_, err := p.callHost(pluginabi.MethodHostStreamClose, req)
	return err
}

func (p *Plugin) HandleMethod(method string, raw []byte) (any, error) {
	switch method {
	case pluginabi.MethodPluginRegister, pluginabi.MethodPluginReconfigure:
		return p.handleRegister(raw)
	case pluginabi.MethodPluginQuiesce:
		return map[string]any{"quiesced": true}, nil
	case pluginabi.MethodPluginShutdown:
		p.closeAllLoginSessions()
		p.cancel()
		return map[string]any{"shutdown": true}, nil
	case pluginabi.MethodAuthIdentifier:
		return rpcIdentifierResponse{
			Identifier:          ProviderID,
			Identifiers:         []string{ProviderID},
			CredentialProviders: []string{ProviderID},
			Entries: []pluginapi.AuthProviderEntry{
				{
					Identifier: ProviderID,
					Name:       "QwenCloud (Token Plan)",
					Logo:       mgmtLogoPath,
				},
			},
		}, nil
	case pluginabi.MethodAuthParse:
		return p.handleAuthParse(raw)
	case pluginabi.MethodAuthRefresh:
		return p.handleAuthRefresh(raw)
	case pluginabi.MethodAuthLoginStart:
		return p.handleAuthLoginStart(raw)
	case pluginabi.MethodAuthLoginPoll:
		return p.handleAuthLoginPoll(raw)
	case pluginabi.MethodModelStatic:
		return p.handleModelStatic(raw)
	case pluginabi.MethodModelForAuth:
		return p.handleModelForAuth(raw)
	case pluginabi.MethodExecutorIdentifier:
		return rpcIdentifierResponse{Identifier: ProviderID, Identifiers: []string{ProviderID}}, nil
	case pluginabi.MethodExecutorExecute:
		return p.handleExecute(raw)
	case pluginabi.MethodExecutorExecuteStream:
		return p.handleExecuteStream(raw)
	case pluginabi.MethodExecutorCountTokens:
		return nil, pluginabi.NewError(pluginabi.ErrorCodeNotImplemented, "count_tokens is not supported by QwenCloud", 501)
	case pluginabi.MethodQuotaIdentifier:
		return p.handleQuotaIdentifier()
	case pluginabi.MethodQuotaDescribe:
		return p.handleQuotaDescribe()
	case pluginabi.MethodQuotaFetch:
		return p.handleQuotaFetch(raw)
	case pluginabi.MethodManagementRegister:
		return p.handleManagementRegister(raw)
	case pluginabi.MethodManagementHandle:
		return p.handleManagementHandle(raw)
	default:
		return nil, fmt.Errorf("unsupported method: %s", method)
	}
}

func (p *Plugin) handleRegister(raw []byte) (any, error) {
	if len(raw) > 0 {
		var in struct {
			ConfigYAML []byte `json:"config_yaml"`
		}
		if err := json.Unmarshal(raw, &in); err == nil && len(in.ConfigYAML) > 0 {
			cfg := ParsePluginConfig(in.ConfigYAML)
			p.mu.Lock()
			p.config = cfg
			if p.qwen != nil && cfg.Region != "" {
				p.qwen.Region = cfg.Region
			}
			p.mu.Unlock()
		}
	}

	return rpcRegistration{
		SchemaVersion: pluginabi.SchemaVersion,
		Metadata: pluginapi.Metadata{
			Name:             "QwenCloud (Token Plan)",
			Version:          Version,
			Author:           "girayk",
			GitHubRepository: "https://github.com/girayk/cpa-qwen-code",
			Logo:             mgmtLogoPath,
			ConfigFields: []pluginapi.ConfigField{
				{
					Name:        "model_prefix",
					Type:        pluginapi.ConfigFieldTypeString,
					Default:     "",
					Description: "Optional prefix for exposed models (e.g. qwencloud -> qwencloud/qwen4-max).",
				},
				{
					Name:        "base_url",
					Type:        pluginapi.ConfigFieldTypeString,
					Default:     "",
					Description: "Optional upstream base URL override. Leave empty to auto-select Token Plan (sk-sp-) or Pay-as-you-go (sk-).",
				},
				{
					Name:        "region",
					Type:        pluginapi.ConfigFieldTypeString,
					Default:     qwencloud.DefaultRegion,
					Description: "QwenCloud region for control-plane & quota calls (default: ap-southeast-1).",
				},
			},
		},
		Capabilities: rpcCapabilities{
			ModelProvider:         true,
			AuthProvider:          true,
			Executor:              true,
			ExecutorModelScope:    pluginapi.ExecutorModelScopeOAuth,
			ExecutorInputFormats:  []string{"chat-completions"},
			ExecutorOutputFormats: []string{"chat-completions"},
			QuotaProvider:         true,
			ManagementAPI:         true,
		},
	}, nil
}
