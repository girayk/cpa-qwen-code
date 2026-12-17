package cpa

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/girayk/cpa-qwen-code/internal/pluginapi"
	"github.com/girayk/cpa-qwen-code/internal/qwencloud"
)

const ProviderID = "qwencloud"

// credentialDoc is the persisted JSON stored inside CLIProxyAPI's auth-dir
// (e.g. qwencloud-<hash>.json) as StorageJSON.
type credentialDoc struct {
	Type              string   `json:"type"`
	APIKey            string   `json:"api_key"`
	PlanType          string   `json:"plan_type"` // "token_plan" | "payg"
	BaseURL           string   `json:"base_url,omitempty"`
	Region            string   `json:"region,omitempty"`
	Label             string   `json:"label,omitempty"`
	Prefix            string   `json:"prefix,omitempty"`
	ProxyURL          string   `json:"proxy_url,omitempty"`
	Disabled          bool     `json:"disabled,omitempty"`
	ExcludedModels    []string `json:"excluded_models,omitempty"`
	OAuthAccessToken  string   `json:"oauth_access_token,omitempty"`
	OAuthRefreshToken string   `json:"oauth_refresh_token,omitempty"`
	OAuthExpiresAt    string   `json:"oauth_expires_at,omitempty"`
	OAuthClientID     string   `json:"oauth_client_id,omitempty"`
	Email             string   `json:"email,omitempty"`
	AliyunID          string   `json:"aliyun_id,omitempty"`
	UpdatedAt         string   `json:"updated_at,omitempty"`
}

// DetectPlanType infers the QwenCloud billing tier from the API key prefix.
func DetectPlanType(apiKey string) string {
	k := strings.TrimSpace(apiKey)
	if strings.HasPrefix(k, "sk-sp-") {
		return "token_plan"
	}
	return "payg"
}

// DefaultBaseURLForKey returns the official QwenCloud inference gateway host for the key prefix.
func DefaultBaseURLForKey(apiKey string) string {
	if DetectPlanType(apiKey) == "token_plan" {
		return qwencloud.DefaultTokenPlanEndpoint
	}
	return qwencloud.DefaultDashScopeEndpoint
}

// ResolveChatCompletionsURL builds the exact OpenAI-compatible chat completions URL.
// Precedence: config override > credential override > automatic prefix-based gateway.
func ResolveChatCompletionsURL(doc *credentialDoc, cfg PluginConfig) string {
	base := strings.TrimSpace(cfg.BaseURL)
	if base == "" && doc != nil {
		base = strings.TrimSpace(doc.BaseURL)
	}
	if base == "" && doc != nil {
		base = DefaultBaseURLForKey(doc.APIKey)
	}
	if base == "" {
		base = qwencloud.DefaultTokenPlanEndpoint
	}
	base = strings.TrimRight(base, "/")
	if strings.HasSuffix(base, "/chat/completions") {
		return base
	}
	if strings.HasSuffix(base, "/compatible-mode/v1") || strings.HasSuffix(base, "/v1") {
		return base + "/chat/completions"
	}
	return base + "/compatible-mode/v1/chat/completions"
}

func validateAPIKey(apiKey string) error {
	k := strings.TrimSpace(apiKey)
	if k == "" {
		return errors.New("API key is required")
	}
	if strings.ContainsAny(k, " \t\r\n") {
		return errors.New("API key must not contain whitespace")
	}
	if !strings.HasPrefix(k, "sk-") || len(k) < 12 {
		return errors.New("API key should start with sk-sp- (Token Plan) or sk- (Pay-as-you-go)")
	}
	return nil
}

func keyShortHash(apiKey string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(apiKey)))
	return hex.EncodeToString(sum[:5])
}

func (d *credentialDoc) normalize() {
	d.Type = ProviderID
	d.APIKey = strings.TrimSpace(d.APIKey)
	d.PlanType = DetectPlanType(d.APIKey)
	d.BaseURL = strings.TrimRight(strings.TrimSpace(d.BaseURL), "/")
	if d.BaseURL == "" && d.APIKey != "" {
		d.BaseURL = DefaultBaseURLForKey(d.APIKey)
	}
	if strings.TrimSpace(d.Region) == "" {
		d.Region = qwencloud.DefaultRegion
	}
	if d.UpdatedAt == "" {
		d.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
}

func (d *credentialDoc) displayLabel() string {
	if s := strings.TrimSpace(d.Label); s != "" {
		return s
	}
	plan := "Pay-as-you-go"
	if d.PlanType == "token_plan" {
		plan = "Token Plan"
	}
	if id := firstNonEmpty(d.Email, d.AliyunID); id != "" {
		return fmt.Sprintf("QwenCloud %s (%s)", plan, id)
	}
	return fmt.Sprintf("QwenCloud %s (%s)", plan, keyShortHash(d.APIKey)[:6])
}

func (d *credentialDoc) hasOAuth() bool {
	return strings.TrimSpace(d.OAuthAccessToken) != ""
}

func (d *credentialDoc) isOAuthExpired() bool {
	if !d.hasOAuth() {
		return true
	}
	if strings.TrimSpace(d.OAuthExpiresAt) == "" {
		return false
	}
	t, err := time.Parse(time.RFC3339, d.OAuthExpiresAt)
	if err != nil {
		return false
	}
	return time.Now().After(t.Add(-1 * time.Minute))
}

func (d *credentialDoc) toAuthData(fileName string) (pluginapi.AuthData, error) {
	d.normalize()
	if fileName == "" {
		fileName = fmt.Sprintf("%s-%s.json", ProviderID, keyShortHash(d.APIKey))
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return pluginapi.AuthData{}, err
	}
	meta := map[string]any{
		"type":            ProviderID,
		"plan_type":       d.PlanType,
		"base_url":        d.BaseURL,
		"region":          d.Region,
		"oauth_connected": d.hasOAuth(),
		"disabled":        d.Disabled,
	}
	if d.Email != "" {
		meta["email"] = d.Email
	}
	if d.AliyunID != "" {
		meta["aliyun_id"] = d.AliyunID
	}
	return pluginapi.AuthData{
		Provider:    ProviderID,
		ID:          fileName,
		FileName:    fileName,
		Label:       d.displayLabel(),
		Prefix:      d.Prefix,
		ProxyURL:    d.ProxyURL,
		Disabled:    d.Disabled,
		StorageJSON: raw,
		Metadata:    meta,
		Attributes: map[string]string{
			"auth_provider": ProviderID,
			"plan_type":     d.PlanType,
		},
		NextRefreshAfter: time.Now().Add(12 * time.Hour),
	}, nil
}

func parseCredential(storageJSON []byte) (*credentialDoc, error) {
	if len(storageJSON) == 0 {
		return nil, errors.New("empty credential payload")
	}
	var doc credentialDoc
	if err := json.Unmarshal(storageJSON, &doc); err != nil {
		return nil, fmt.Errorf("invalid credential JSON: %w", err)
	}
	doc.normalize()
	if err := validateAPIKey(doc.APIKey); err != nil {
		return nil, err
	}
	return &doc, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
