package cpa

import (
	"context"
	"encoding/json"
	"path"
	"strings"
	"time"

	"github.com/girayk/cpa-qwen-code/internal/pluginapi"
	"github.com/girayk/cpa-qwen-code/internal/qwencloud"
)

const modelCacheTTL = 15 * time.Minute

type fallbackModelDef struct {
	ID        string
	Name      string
	Vision    bool
	Reasoning bool
}

// Fallback chat models for QwenCloud Personal Token Plan used only if the live
// unauthenticated catalog endpoint is unreachable.
var fallbackModels = []fallbackModelDef{
	{ID: "auto", Name: "Auto", Reasoning: true},
	{ID: "qwen4-max", Name: "Qwen4-Max", Vision: true, Reasoning: true},
	{ID: "qwen3.8-max", Name: "Qwen3.8-Max", Vision: true, Reasoning: true},
	{ID: "qwen3.8-flash", Name: "Qwen3.8-Flash", Vision: true, Reasoning: true},
	{ID: "qwen3.7-plus", Name: "Qwen3.7-Plus", Vision: true, Reasoning: true},
	{ID: "qwen3.7-max", Name: "Qwen3.7-Max", Reasoning: true},
	{ID: "qwen3.6-flash", Name: "Qwen3.6-Flash", Vision: true, Reasoning: true},
	{ID: "deepseek-v4.1-flash", Name: "DeepSeek-V4.1-Flash", Vision: true, Reasoning: true},
	{ID: "deepseek-v4-pro", Name: "DeepSeek-V4-Pro", Reasoning: true},
	{ID: "glm-5.4", Name: "GLM-5.4", Vision: true, Reasoning: true},
	{ID: "glm-5.3", Name: "GLM-5.3", Reasoning: true},
}

func (p *Plugin) cachedLiveModels() []qwencloud.TokenPlanModel {
	p.modelsMu.Lock()
	if len(p.modelsCache) > 0 && time.Now().Before(p.modelsExpires) {
		out := append([]qwencloud.TokenPlanModel(nil), p.modelsCache...)
		p.modelsMu.Unlock()
		return out
	}
	p.modelsMu.Unlock()

	ctx, cancel := context.WithTimeout(p.ctx, 10*time.Second)
	defer cancel()
	live, err := p.qwenClient().ListPersonalTokenPlanModels(ctx)
	if err == nil && len(live) > 0 {
		chatOnly := make([]qwencloud.TokenPlanModel, 0, len(live))
		for _, m := range live {
			if m.HasCapability("TG") {
				chatOnly = append(chatOnly, m)
			}
		}
		if len(chatOnly) > 0 {
			p.modelsMu.Lock()
			p.modelsCache = chatOnly
			p.modelsExpires = time.Now().Add(modelCacheTTL)
			p.modelsMu.Unlock()
			return append([]qwencloud.TokenPlanModel(nil), chatOnly...)
		}
	}

	// Fall back to stale cache if available, otherwise embedded defaults.
	p.modelsMu.Lock()
	stale := append([]qwencloud.TokenPlanModel(nil), p.modelsCache...)
	p.modelsMu.Unlock()
	if len(stale) > 0 {
		return stale
	}

	out := make([]qwencloud.TokenPlanModel, 0, len(fallbackModels))
	for _, m := range fallbackModels {
		caps := []string{"TG"}
		if m.Vision {
			caps = append(caps, "VU")
		}
		if m.Reasoning {
			caps = append(caps, "Reasoning")
		}
		out = append(out, qwencloud.TokenPlanModel{
			ModelID:      m.ID,
			Provider:     ProviderID,
			Name:         m.Name,
			Capabilities: caps,
		})
	}
	return out
}

func toModelInfos(models []qwencloud.TokenPlanModel, prefix string) []pluginapi.ModelInfo {
	prefix = strings.Trim(strings.TrimSpace(prefix), "/")
	out := make([]pluginapi.ModelInfo, 0, len(models))
	for _, m := range models {
		id := m.ModelID
		if prefix != "" {
			id = prefix + "/" + m.ModelID
		}
		mods := []string{"text"}
		if m.HasCapability("VU") {
			mods = append(mods, "image")
		}
		var thinking *pluginapi.ThinkingSupport
		if m.HasCapability("Reasoning") {
			thinking = &pluginapi.ThinkingSupport{DynamicAllowed: true, ZeroAllowed: true}
		}
		ownedBy := strings.TrimSpace(m.Provider)
		if ownedBy == "" {
			ownedBy = ProviderID
		}
		displayName := strings.TrimSpace(m.Name)
		if displayName == "" {
			displayName = m.ModelID
		}
		out = append(out, pluginapi.ModelInfo{
			ID:                         id,
			Object:                     "model",
			OwnedBy:                    ownedBy,
			Type:                       "chat",
			DisplayName:                displayName,
			Name:                       m.ModelID,
			Description:                m.Description,
			SupportedGenerationMethods: []string{"chat"},
			SupportedParameters:        []string{"temperature", "top_p", "max_tokens", "stream", "tools", "tool_choice", "response_format"},
			SupportedInputModalities:   mods,
			SupportedOutputModalities:  []string{"text"},
			Thinking:                   thinking,
		})
	}
	return out
}

// CleanModelName strips an optional configured prefix (e.g. "qwencloud/qwen4-max" -> "qwen4-max").
func CleanModelName(model, prefix string) string {
	m := strings.TrimSpace(model)
	p := strings.Trim(strings.TrimSpace(prefix), "/")
	if p != "" {
		if trimmed, ok := strings.CutPrefix(m, p+"/"); ok {
			return trimmed
		}
	}
	return m
}

func (p *Plugin) handleModelStatic(_ []byte) (any, error) {
	// Scope is ExecutorModelScopeOAuth, so models are published per auth record.
	return pluginapi.ModelResponse{Provider: ProviderID, Models: []pluginapi.ModelInfo{}}, nil
}

func (p *Plugin) handleModelForAuth(raw []byte) (any, error) {
	var req pluginapi.AuthModelRequest
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
	}

	var doc credentialDoc
	if len(req.StorageJSON) > 0 {
		_ = json.Unmarshal(req.StorageJSON, &doc)
	}
	metadataDisabled, _ := req.Metadata["disabled"].(bool)
	if doc.Disabled || metadataDisabled {
		return pluginapi.ModelResponse{Provider: ProviderID, Models: []pluginapi.ModelInfo{}}, nil
	}

	prefix := strings.Trim(strings.TrimSpace(firstNonEmpty(doc.Prefix, p.Config().ModelPrefix)), "/")
	all := toModelInfos(p.cachedLiveModels(), prefix)

	rules := append([]string{}, req.Host.ExcludedModels[ProviderID]...)
	rules = append(rules, doc.ExcludedModels...)
	if len(rules) == 0 {
		return pluginapi.ModelResponse{Provider: ProviderID, Models: all}, nil
	}

	filtered := make([]pluginapi.ModelInfo, 0, len(all))
	for _, m := range all {
		if !matchesAnyRule(m, rules) {
			filtered = append(filtered, m)
		}
	}
	return pluginapi.ModelResponse{Provider: ProviderID, Models: filtered}, nil
}

func matchesAnyRule(m pluginapi.ModelInfo, rules []string) bool {
	for _, r := range rules {
		pat := strings.ToLower(strings.TrimSpace(r))
		if pat == "" {
			continue
		}
		if ok, _ := path.Match(pat, strings.ToLower(m.ID)); ok {
			return true
		}
		if ok, _ := path.Match(pat, strings.ToLower(m.Name)); ok {
			return true
		}
	}
	return false
}
