package cpa

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/girayk/cpa-qwen-code/internal/pluginapi"
)

//go:embed logo.png
var logoPNG []byte

const mgmtLogoPath = "/v0/resource/plugins/" + ProviderID + "/logo.png"

func (p *Plugin) handleManagementRegister(_ []byte) (any, error) {
	return pluginapi.ManagementRegistrationResponse{
		Routes: []pluginapi.ManagementRoute{
			{
				Method:      http.MethodGet,
				Path:        "/v0/management/qwencloud/health",
				Description: "QwenCloud plugin version and configuration status",
			},
		},
		Resources: []pluginapi.ResourceRoute{
			{
				Path:        "/logo.png",
				Description: "QwenCloud plugin logo",
			},
		},
	}, nil
}

func (p *Plugin) handleManagementHandle(raw []byte) (any, error) {
	var req pluginapi.ManagementRequest
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &req)
	}
	cleanPath := strings.ToLower(req.Path)
	if i := strings.IndexByte(cleanPath, '?'); i >= 0 {
		cleanPath = cleanPath[:i]
	}

	if strings.HasSuffix(cleanPath, "/logo.png") {
		h := http.Header{}
		h.Set("Content-Type", "image/png")
		h.Set("Cache-Control", "public, max-age=86400")
		return pluginapi.ManagementResponse{
			StatusCode: http.StatusOK,
			Headers:    h,
			Body:       logoPNG,
		}, nil
	}

	if strings.HasSuffix(cleanPath, "/health") {
		cfg := p.Config()
		body, _ := json.Marshal(map[string]any{
			"ok":           true,
			"provider":     ProviderID,
			"version":      Version,
			"region":       cfg.Region,
			"model_prefix": cfg.ModelPrefix,
			"base_url":     cfg.BaseURL,
		})
		h := http.Header{}
		h.Set("Content-Type", "application/json; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		return pluginapi.ManagementResponse{
			StatusCode: http.StatusOK,
			Headers:    h,
			Body:       body,
		}, nil
	}

	h := http.Header{}
	h.Set("Content-Type", "application/json; charset=utf-8")
	return pluginapi.ManagementResponse{
		StatusCode: http.StatusNotFound,
		Headers:    h,
		Body:       []byte(`{"error":"not found"}`),
	}, nil
}
