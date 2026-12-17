// Package pluginapi defines the subset of CLIProxyAPI v8 plugin RPC schemas used by this plugin.
// Field names and JSON tags match github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi (v8.1.29).
package pluginapi

import (
	"net/http"
	"net/url"
	"time"
)

type ConfigFieldType string

const (
	ConfigFieldTypeString  ConfigFieldType = "string"
	ConfigFieldTypeBoolean ConfigFieldType = "boolean"
	ConfigFieldTypeEnum    ConfigFieldType = "enum"
)

type ConfigField struct {
	Name        string
	Type        ConfigFieldType
	Default     any
	EnumValues  []string
	Description string
}

type Metadata struct {
	Name             string
	Version          string
	Author           string
	GitHubRepository string
	Logo             string
	ConfigFields     []ConfigField
}

type ExecutorModelScope string

const (
	ExecutorModelScopeOAuth ExecutorModelScope = "oauth"
)

type ModelAlias struct {
	Name  string
	Alias string
	Fork  bool
}

type HostConfigSummary struct {
	AuthDir          string
	ProxyURL         string
	ForceModelPrefix bool
	OAuthModelAlias  map[string][]ModelAlias
	ExcludedModels   map[string][]string
}

type ThinkingSupport struct {
	Min            int   `json:"min,omitempty"`
	Max            int   `json:"max,omitempty"`
	ZeroAllowed    bool  `json:"zero_allowed,omitempty"`
	DynamicAllowed bool  `json:"dynamic_allowed,omitempty"`
}

type ModelInfo struct {
	ID                         string
	Object                     string
	Created                    int64
	OwnedBy                    string
	Type                       string
	DisplayName                string
	Name                       string
	Version                    string
	Description                string
	InputTokenLimit            int64
	OutputTokenLimit           int64
	SupportedGenerationMethods []string
	ContextLength              int64
	MaxCompletionTokens        int64
	SupportedParameters        []string
	SupportedInputModalities   []string
	SupportedOutputModalities  []string
	Thinking                   *ThinkingSupport
	UserDefined                bool
}

type AuthData struct {
	Provider         string
	ID               string
	FileName         string
	Label            string
	Prefix           string
	ProxyURL         string
	Disabled         bool
	StorageJSON      []byte
	Metadata         map[string]any
	Attributes       map[string]string
	NextRefreshAfter time.Time
}

type AuthProviderEntry struct {
	Identifier string `json:"identifier"`
	Name       string `json:"name,omitempty"`
	Logo       string `json:"logo,omitempty"`
}

type AuthParseRequest struct {
	Provider string
	Path     string
	FileName string
	RawJSON  []byte
	Host     HostConfigSummary
}

type AuthParseResponse struct {
	Handled bool
	Auth    AuthData
	Auths   []AuthData
}

type AuthLoginStartRequest struct {
	Provider string
	BaseURL  string
	Host     HostConfigSummary
	Metadata map[string]any
}

type AuthLoginStartResponse struct {
	Provider  string
	URL       string
	State     string
	ExpiresAt time.Time
	Metadata  map[string]any
}

type AuthLoginPollRequest struct {
	Provider string
	State    string
	Host     HostConfigSummary
	Metadata map[string]any
}

type AuthLoginStatus string

const (
	AuthLoginStatusPending AuthLoginStatus = "pending"
	AuthLoginStatusSuccess AuthLoginStatus = "success"
	AuthLoginStatusError   AuthLoginStatus = "error"
)

type AuthLoginPollResponse struct {
	Status  AuthLoginStatus
	Message string
	Auth    AuthData
	Auths   []AuthData
}

type AuthRefreshRequest struct {
	AuthID       string
	AuthProvider string
	StorageJSON  []byte
	Metadata     map[string]any
	Attributes   map[string]string
	Host         HostConfigSummary
}

type AuthRefreshResponse struct {
	Auth             AuthData
	NextRefreshAfter time.Time
}

type AuthModelRequest struct {
	Plugin       Metadata
	AuthID       string
	AuthProvider string
	StorageJSON  []byte
	Metadata     map[string]any
	Attributes   map[string]string
	Host         HostConfigSummary
}

type ModelResponse struct {
	Provider   string
	Models     []ModelInfo
	AuthUpdate AuthData
}

type ExecutorRequest struct {
	AuthID          string
	AuthProvider    string
	Model           string
	Format          string
	Stream          bool
	Alt             string
	Headers         http.Header
	Query           url.Values
	OriginalRequest []byte
	SourceFormat    string
	Payload         []byte
	Metadata        map[string]any
	StorageJSON     []byte
	AuthMetadata    map[string]any
	AuthAttributes  map[string]string
}

type ExecutorResponse struct {
	Payload  []byte
	Headers  http.Header
	Metadata map[string]any
}

type QuotaDescribeResponse struct {
	SupportedProviders []string `json:"supported_providers,omitempty"`
	DisplayName        string   `json:"display_name,omitempty"`
	SupportsReset      bool     `json:"supports_reset,omitempty"`
}

type QuotaFetchRequest struct {
	AuthIndex  string            `json:"auth_index"`
	AuthID     string            `json:"auth_id"`
	Provider   string            `json:"provider"`
	StorageJSON []byte           `json:"storage_json,omitempty"`
	Metadata   map[string]any    `json:"metadata,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty"`
	Host       HostConfigSummary `json:"host,omitempty"`
}

type QuotaSubscription struct {
	Plan     string `json:"plan,omitempty"`
	TierName string `json:"tierName,omitempty"`
	TierID   string `json:"tierId,omitempty"`
}

type QuotaBucket struct {
	Window            string  `json:"window,omitempty"`
	RemainingFraction float64 `json:"remainingFraction"`
	ResetTime         string  `json:"resetTime,omitempty"`
	Description       string  `json:"description,omitempty"`
}

type QuotaGroup struct {
	DisplayName string        `json:"displayName,omitempty"`
	Buckets     []QuotaBucket `json:"buckets,omitempty"`
}

type QuotaMetric struct {
	Key      string  `json:"key"`
	Label    string  `json:"label"`
	Value    float64 `json:"value"`
	Unit     string  `json:"unit,omitempty"`
	Format   string  `json:"format,omitempty"`
	Currency string  `json:"currency,omitempty"`
}

type QuotaFetchResponse struct {
	Subscription       *QuotaSubscription `json:"subscription,omitempty"`
	Summary            []QuotaMetric      `json:"summary,omitempty"`
	ServerTimeOffsetMs int64              `json:"serverTimeOffsetMs,omitempty"`
	Groups             []QuotaGroup       `json:"groups,omitempty"`
}

type ManagementRoute struct {
	Method      string
	Path        string
	Menu        string
	Description string
}

type ResourceRoute struct {
	Path        string
	Menu        string
	Description string
}

type ManagementRegistrationResponse struct {
	Routes    []ManagementRoute
	Resources []ResourceRoute
}

type ManagementRequest struct {
	Method  string
	Path    string
	Headers http.Header
	Query   url.Values
	Body    []byte
}

type ManagementResponse struct {
	StatusCode int
	Headers    http.Header
	Body       []byte
}
