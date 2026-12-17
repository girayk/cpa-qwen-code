package cpa

import (
	"bufio"
	"bytes"
	"strings"
)

// PluginConfig holds user-configurable options under plugins.configs.qwencloud.
type PluginConfig struct {
	ModelPrefix string
	BaseURL     string
	Region      string
}

func DefaultPluginConfig() PluginConfig {
	return PluginConfig{
		Region: "ap-southeast-1",
	}
}

// ParsePluginConfig reads flat key: value YAML fields without external dependencies.
func ParsePluginConfig(raw []byte) PluginConfig {
	cfg := DefaultPluginConfig()
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			// Strip trailing comment only when outside quotes.
			prefix := strings.TrimSpace(line[:idx])
			if !strings.HasPrefix(prefix, `"`) && !strings.HasPrefix(prefix, `'`) {
				line = prefix
			}
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		val = strings.Trim(val, `"'`)
		switch key {
		case "model_prefix":
			cfg.ModelPrefix = strings.Trim(val, "/")
		case "base_url":
			cfg.BaseURL = strings.TrimRight(val, "/")
		case "region":
			if val != "" {
				cfg.Region = val
			}
		}
	}
	return cfg
}
