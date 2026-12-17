// Package qwencloud implements QwenCloud control-plane protocols matching
// the official QwenCloud/qwencloud-cli (OAuth device flow, cs-data token exchange,
// Personal Token Plan subscription/quota/usage, and Token Plan model catalog).
package qwencloud

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	DefaultAuthEndpoint      = "https://t.qwencloud.com"
	DefaultAPIEndpoint       = "https://cli.qwencloud.com"
	DefaultCsDataEndpoint    = "https://ap-southeast-1-cs-data.qwencloud.com"
	DefaultDashScopeEndpoint = "https://dashscope-intl.aliyuncs.com"
	DefaultTokenPlanEndpoint = "https://token-plan.ap-southeast-1.maas.aliyuncs.com"
	DefaultRegion            = "ap-southeast-1"
	DefaultLanguage          = "en-US"
	DefaultUserAgent         = "qwencloud-cli/1.0.0"

	SoloBuyCommodityCode = "sfm_tokenplansolo_public_intl"

	apiProductGateway  = "sfm_bailian"
	apiActionGateway   = "IntlBroadScopeAspnGateway"
	apiVersionGateway  = "1.0"
	apiProductRegional = "ModelStudioRegional"
	apiActionGenToken  = "GenerateCLIAccessToken"
	apiVersionGenToken = "2026-02-10"

	apiSoloSubscription = "zeldaHttp.apikeyMgr./tokenplan/personal/api/v2/subscription"
	apiSoloQuotaConfig  = "zeldaHttp.apikeyMgr./tokenplan/personal/api/v2/quota-config"
	apiSoloUsage        = "zeldaHttp.apikeyMgr./tokenplan/personal/api/v2/usage"
	apiSupportedModels  = "zeldaHttp.dashscopeModel./zelda/api/v1/modelCenter/listTokenPlanModels"

	csDataTokenTTL = 20 * time.Minute
)

var consoleSites = map[string]string{
	"ap-southeast-1": "QWENCLOUD",
	"cn-beijing":     "CN_BEIJING_QWENCLOUD",
	"us-east-1":      "US_EAST_1_QWENCLOUD",
	"eu-central-1":   "EU_CENTRAL_1_QWENCLOUD",
	"cn-hongkong":    "CN_HONGKONG_QWENCLOUD",
	"ap-northeast-1": "AP_NORTHEAST_1_QWENCLOUD",
}

// TierDisplayName maps QwenCloud Personal Token Plan spec codes to human-readable labels.
func TierDisplayName(specCode string) string {
	switch strings.ToLower(strings.TrimSpace(specCode)) {
	case "lite":
		return "Lite"
	case "essential":
		return "Essential"
	case "standard":
		return "Standard"
	case "pro":
		return "Pro"
	default:
		if specCode == "" {
			return "Personal"
		}
		return strings.ToUpper(specCode[:1]) + specCode[1:]
	}
}

// ErrCsDataAuth is returned when the cs-data gateway rejects the derived CLI access token.
var ErrCsDataAuth = errors.New("qwencloud cs-data authentication rejected")

// Client communicates with QwenCloud control-plane endpoints.
type Client struct {
	AuthEndpoint   string
	APIEndpoint    string
	CsDataEndpoint string
	Region         string
	UserAgent      string
	HTTPClient     *http.Client

	csMu    sync.Mutex
	csCache map[string]cachedCsToken
}

type cachedCsToken struct {
	token     string
	expiresAt time.Time
}

// NewClient constructs a Client pointing at QwenCloud's international production endpoints.
func NewClient() *Client {
	return &Client{
		AuthEndpoint:   DefaultAuthEndpoint,
		APIEndpoint:    DefaultAPIEndpoint,
		CsDataEndpoint: DefaultCsDataEndpoint,
		Region:         DefaultRegion,
		UserAgent:      DefaultUserAgent,
		HTTPClient: &http.Client{
			Timeout: 30 * time.Second,
			// Match qwencloud-cli: cs-data intermittently 302-redirects to an error page;
			// surface redirects explicitly so callers can retry cleanly instead of parsing HTML.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		csCache: make(map[string]cachedCsToken),
	}
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return http.DefaultClient
}

func (c *Client) userAgent() string {
	if strings.TrimSpace(c.UserAgent) != "" {
		return c.UserAgent
	}
	return DefaultUserAgent
}

func (c *Client) region() string {
	if r := strings.TrimSpace(c.Region); r != "" {
		return r
	}
	return DefaultRegion
}

// NewUUID generates a random UUID v4 string.
func NewUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// NewPKCE generates an RFC 7636 S256 verifier and challenge pair (32 bytes = 43 chars, matching qwencloud-cli).
func NewPKCE() (verifier, challenge string) {
	var b [32]byte
	_, _ = rand.Read(b[:])
	verifier = base64.RawURLEncoding.EncodeToString(b[:])
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge
}

// DeviceCodeInit holds the result of POST /cli/device/code.
type DeviceCodeInit struct {
	ClientID        string `json:"client_id"`
	Token           string `json:"token"`
	VerificationURL string `json:"verification_url"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
	CodeVerifier    string `json:"-"`
}

// UserInfo represents the QwenCloud identity returned from the device flow or /api/account/info.json.
type UserInfo struct {
	ID       int64  `json:"id,omitempty"`
	Email    string `json:"email,omitempty"`
	AliyunID string `json:"aliyun_id,omitempty"`
}

// DeviceTokenPoll holds the result of POST /cli/device/token.
type DeviceTokenPoll struct {
	Status       string   `json:"status"` // authorization_pending | slow_down | complete | expired_token | access_denied
	AccessToken  string   `json:"-"`
	RefreshToken string   `json:"-"`
	ExpiresAt    string   `json:"expires_at,omitempty"`
	User         UserInfo `json:"user,omitempty"`
}

// StartDeviceFlow starts the QwenCloud CLI OAuth 2.0 device flow with PKCE (S256).
func (c *Client) StartDeviceFlow(ctx context.Context, clientID string) (*DeviceCodeInit, error) {
	if strings.TrimSpace(clientID) == "" {
		clientID = NewUUID()
	}
	verifier, challenge := NewPKCE()

	base := strings.TrimRight(c.AuthEndpoint, "/")
	q := url.Values{}
	q.Set("client_id", clientID)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	endpoint := base + "/cli/device/code?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.userAgent())

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("device flow init failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("device flow init HTTP %d: %s", resp.StatusCode, truncate(string(body), 300))
	}

	var raw struct {
		Success bool `json:"Success"`
		Data    *struct {
			Token           string `json:"Token"`
			VerificationURL string `json:"VerificationUrl"`
			ExpiresIn       int    `json:"ExpiresIn"`
			Interval        int    `json:"Interval"`
		} `json:"Data"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("decode device flow init: %w", err)
	}
	if !raw.Success || raw.Data == nil || raw.Data.Token == "" || raw.Data.VerificationURL == "" {
		return nil, fmt.Errorf("device flow init returned unsuccessful response: %s", truncate(string(body), 300))
	}
	interval := raw.Data.Interval
	if interval <= 0 {
		interval = 3
	}
	return &DeviceCodeInit{
		ClientID:        clientID,
		Token:           raw.Data.Token,
		VerificationURL: raw.Data.VerificationURL,
		ExpiresIn:       raw.Data.ExpiresIn,
		Interval:        interval,
		CodeVerifier:    verifier,
	}, nil
}

// PollDeviceFlow polls POST /cli/device/token once.
func (c *Client) PollDeviceFlow(ctx context.Context, clientID, deviceToken, codeVerifier string) (*DeviceTokenPoll, error) {
	base := strings.TrimRight(c.AuthEndpoint, "/")
	q := url.Values{}
	q.Set("client_id", clientID)
	q.Set("token", deviceToken)
	if codeVerifier != "" {
		q.Set("code_verifier", codeVerifier)
	}
	endpoint := base + "/cli/device/token?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.userAgent())

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		msg := strings.ToLower(string(body))
		switch {
		case strings.Contains(msg, "expired"):
			return &DeviceTokenPoll{Status: "expired_token"}, nil
		case strings.Contains(msg, "access_denied"):
			return &DeviceTokenPoll{Status: "access_denied"}, nil
		case strings.Contains(msg, "slow_down"):
			return &DeviceTokenPoll{Status: "slow_down"}, nil
		default:
			return nil, fmt.Errorf("device flow poll HTTP %d: %s", resp.StatusCode, truncate(string(body), 300))
		}
	}

	type flexUser struct {
		ID           int64  `json:"Id"`
		IDSnake      int64  `json:"id"`
		Email        string `json:"Email"`
		EmailSnake   string `json:"email"`
		AliyunID     string `json:"AliyunId"`
		AliyunCamel  string `json:"aliyunId"`
		AliyunSnake  string `json:"aliyun_id"`
		Org          string `json:"Organization"`
		OrgSnake     string `json:"organization"`
	}
	type flexCreds struct {
		AccessToken       string    `json:"AccessToken"`
		AccessTokenSnake  string    `json:"access_token"`
		RefreshToken      string    `json:"RefreshToken"`
		RefreshTokenSnake string    `json:"refresh_token"`
		ExpireTime        string    `json:"ExpireTime"`
		ExpireTimeSnake   string    `json:"expire_time"`
		ExpiresAt         string    `json:"expires_at"`
		User              *flexUser `json:"User"`
		UserSnake         *flexUser `json:"user"`
	}
	var raw struct {
		Success bool `json:"Success"`
		Data    *struct {
			Status           string     `json:"Status"`
			StatusSnake      string     `json:"status"`
			Credentials      *flexCreds `json:"Credentials"`
			CredentialsSnake *flexCreds `json:"credentials"`
		} `json:"Data"`
		Status           string     `json:"status"`
		Credentials      *flexCreds `json:"credentials"`
		CredentialsSnake *flexCreds `json:"Credentials"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("decode device flow poll: %w", err)
	}

	status := raw.Status
	if raw.Data != nil {
		status = firstNonEmpty(raw.Data.Status, raw.Data.StatusSnake, status)
	}
	status = strings.ToLower(strings.TrimSpace(status))
	if status == "" {
		status = "authorization_pending"
	}
	if status != "complete" && status != "success" && status != "authorized" {
		return &DeviceTokenPoll{Status: status}, nil
	}

	var cr *flexCreds
	if raw.Data != nil {
		cr = raw.Data.Credentials
		if cr == nil {
			cr = raw.Data.CredentialsSnake
		}
	}
	if cr == nil {
		cr = raw.Credentials
	}
	if cr == nil {
		cr = raw.CredentialsSnake
	}

	out := &DeviceTokenPoll{Status: "complete"}
	if cr != nil {
		out.AccessToken = firstNonEmpty(cr.AccessToken, cr.AccessTokenSnake)
		out.RefreshToken = firstNonEmpty(cr.RefreshToken, cr.RefreshTokenSnake)
		out.ExpiresAt = firstNonEmpty(cr.ExpireTime, cr.ExpireTimeSnake, cr.ExpiresAt)
		u := cr.User
		if u == nil {
			u = cr.UserSnake
		}
		if u != nil {
			uid := u.ID
			if uid == 0 {
				uid = u.IDSnake
			}
			out.User = UserInfo{
				ID:       uid,
				Email:    firstNonEmpty(u.Email, u.EmailSnake),
				AliyunID: firstNonEmpty(u.AliyunID, u.AliyunCamel, u.AliyunSnake, u.Org, u.OrgSnake),
			}
		}
	}
	if out.AccessToken == "" {
		return nil, fmt.Errorf("device flow completed without access token (payload keys: %s)", jsonKeysSummary(body))
	}
	return out, nil
}

// GetAccountInfo verifies an OAuth access token and returns the user's email/AliyunID.
func (c *Client) GetAccountInfo(ctx context.Context, accessToken string) (UserInfo, error) {
	endpoint := strings.TrimRight(c.APIEndpoint, "/") + "/api/account/info.json"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return UserInfo{}, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("User-Agent", c.userAgent())

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return UserInfo{}, err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return UserInfo{}, fmt.Errorf("account info HTTP %d: %s", resp.StatusCode, truncate(string(body), 200))
	}
	var out struct {
		Data struct {
			AliyunID string `json:"aliyunId"`
			Email    string `json:"email"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return UserInfo{}, err
	}
	return UserInfo{AliyunID: out.Data.AliyunID, Email: out.Data.Email}, nil
}

func (c *Client) generateCLIAccessToken(ctx context.Context, oauthToken string) (string, error) {
	endpoint := strings.TrimRight(c.APIEndpoint, "/") + "/data/v2/api.json"
	payload := map[string]any{
		"product": apiProductRegional,
		"action":  apiActionGenToken,
		"version": apiVersionGenToken,
		"region":  c.region(),
		"params":  map[string]any{},
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+oauthToken)
	req.Header.Set("User-Agent", c.userAgent())

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("GenerateCLIAccessToken failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return "", fmt.Errorf("%w: HTTP %d", ErrCsDataAuth, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GenerateCLIAccessToken HTTP %d: %s", resp.StatusCode, truncate(string(body), 300))
	}

	var env struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Data    struct {
			CLIAccessToken string `json:"cliAccessToken"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return "", fmt.Errorf("decode GenerateCLIAccessToken: %w", err)
	}
	if env.Code != "200" {
		return "", fmt.Errorf("GenerateCLIAccessToken gateway code=%s: %s", env.Code, env.Message)
	}
	if strings.TrimSpace(env.Data.CLIAccessToken) == "" || env.Data.CLIAccessToken == oauthToken {
		return "", errors.New("GenerateCLIAccessToken returned empty or unchanged token")
	}
	return env.Data.CLIAccessToken, nil
}

func tokenCacheKey(oauthToken string) string {
	sum := sha256.Sum256([]byte(oauthToken))
	return hex.EncodeToString(sum[:8])
}

func (c *Client) acquireCsDataToken(ctx context.Context, oauthToken string, forceRefresh bool) (string, error) {
	key := tokenCacheKey(oauthToken)
	if !forceRefresh {
		c.csMu.Lock()
		cached, ok := c.csCache[key]
		c.csMu.Unlock()
		if ok && time.Now().Before(cached.expiresAt) {
			return cached.token, nil
		}
	}
	tok, err := c.generateCLIAccessToken(ctx, oauthToken)
	if err != nil {
		return "", err
	}
	c.csMu.Lock()
	c.csCache[key] = cachedCsToken{token: tok, expiresAt: time.Now().Add(csDataTokenTTL)}
	c.csMu.Unlock()
	return tok, nil
}

func (c *Client) invalidateCsDataToken(oauthToken string) {
	c.csMu.Lock()
	delete(c.csCache, tokenCacheKey(oauthToken))
	c.csMu.Unlock()
}

func (c *Client) callCsDataRaw(ctx context.Context, api string, data map[string]any, bearerToken string, expectedCode string) (json.RawMessage, error) {
	region := c.region()
	consoleSite := consoleSites[region]
	if consoleSite == "" {
		consoleSite = "QWENCLOUD"
	}
	dataCopy := make(map[string]any, len(data)+1)
	for k, v := range data {
		dataCopy[k] = v
	}
	dataCopy["cornerstoneParam"] = map[string]any{
		"protocol":       "V2",
		"console":        "ONE_CONSOLE",
		"xsp_lang":       DefaultLanguage,
		"productCode":    "p_efm",
		"switchUserType": 3,
		"consoleSite":    consoleSite,
	}
	paramsBytes, err := json.Marshal(map[string]any{
		"Api":  api,
		"V":    apiVersionGateway,
		"Data": dataCopy,
	})
	if err != nil {
		return nil, err
	}

	u, err := url.Parse(strings.TrimRight(c.CsDataEndpoint, "/"))
	if err != nil {
		return nil, err
	}
	u.Path = "/cli/api.json"
	q := url.Values{}
	q.Set("action", apiActionGateway)
	q.Set("product", apiProductGateway)
	q.Set("api", api)
	u.RawQuery = q.Encode()

	form := url.Values{}
	form.Set("params", string(paramsBytes))
	form.Set("region", region)
	formBody := form.Encode()

	doOnce := func() ([]byte, int, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(formBody))
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("User-Agent", c.userAgent())
		if bearerToken != "" {
			req.Header.Set("Authorization", "Bearer "+bearerToken)
		}
		resp, err := c.httpClient().Do(req)
		if err != nil {
			return nil, 0, err
		}
		defer resp.Body.Close()
		b, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		return b, resp.StatusCode, readErr
	}

	body, status, err := doOnce()
	// Retry once on transient transport error or intermittent 302 redirect (matching qwencloud-cli).
	if err != nil || (status >= 300 && status < 400) {
		body, status, err = doOnce()
	}
	if err != nil {
		return nil, fmt.Errorf("cs-data %s failed: %w", api, err)
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return nil, fmt.Errorf("%w: HTTP %d", ErrCsDataAuth, status)
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("cs-data %s HTTP %d: %s", api, status, truncate(string(body), 300))
	}

	var outer struct {
		Code            string `json:"code"`
		SuccessResponse bool   `json:"successResponse"`
		Data            struct {
			Success   bool   `json:"success"`
			ErrorCode string `json:"errorCode"`
			DataV2    struct {
				Ret  []string        `json:"ret"`
				Data json.RawMessage `json:"data"`
			} `json:"DataV2"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &outer); err != nil {
		return nil, fmt.Errorf("decode cs-data outer %s: %w", api, err)
	}
	if outer.Code != "200" || !outer.SuccessResponse {
		return nil, fmt.Errorf("cs-data %s rejected: code=%s", api, outer.Code)
	}
	if !outer.Data.Success && outer.Data.ErrorCode == "BailianGateway.Login.NotLogined" {
		return nil, ErrCsDataAuth
	}
	if !outer.Data.Success || outer.Data.ErrorCode != "" {
		return nil, fmt.Errorf("cs-data %s gateway error: %s", api, outer.Data.ErrorCode)
	}
	if len(outer.Data.DataV2.Ret) == 0 || !strings.HasPrefix(outer.Data.DataV2.Ret[0], "SUCCESS::") {
		ret := ""
		if len(outer.Data.DataV2.Ret) > 0 {
			ret = outer.Data.DataV2.Ret[0]
		}
		return nil, fmt.Errorf("cs-data %s ret=%s", api, ret)
	}

	var business struct {
		Code    json.RawMessage `json:"code"`
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(outer.Data.DataV2.Data, &business); err != nil {
		return nil, fmt.Errorf("decode cs-data business %s: %w", api, err)
	}
	codeStr := strings.Trim(string(business.Code), `"`)
	if !business.Success || (expectedCode != "" && codeStr != expectedCode) {
		return nil, fmt.Errorf("cs-data %s business error: code=%s success=%v", api, codeStr, business.Success)
	}
	return outer.Data.DataV2.Data, nil
}

func (c *Client) callCsDataAuthed(ctx context.Context, oauthToken, api string, data map[string]any, expectedCode string) (json.RawMessage, error) {
	if strings.TrimSpace(oauthToken) == "" {
		return nil, ErrCsDataAuth
	}
	csToken, err := c.acquireCsDataToken(ctx, oauthToken, false)
	if err != nil {
		return nil, err
	}
	res, err := c.callCsDataRaw(ctx, api, data, csToken, expectedCode)
	if errors.Is(err, ErrCsDataAuth) {
		c.invalidateCsDataToken(oauthToken)
		csToken, err = c.acquireCsDataToken(ctx, oauthToken, true)
		if err != nil {
			return nil, err
		}
		return c.callCsDataRaw(ctx, api, data, csToken, expectedCode)
	}
	return res, err
}

// TokenPlanModel describes one entry from listTokenPlanModels.
type TokenPlanModel struct {
	ModelID      string
	Provider     string
	Name         string
	Description  string
	Capabilities []string
}

func (m TokenPlanModel) HasCapability(capName string) bool {
	for _, c := range m.Capabilities {
		if strings.EqualFold(c, capName) {
			return true
		}
	}
	return false
}

// ListPersonalTokenPlanModels fetches the live catalog of Personal Token Plan models (no auth required).
func (c *Client) ListPersonalTokenPlanModels(ctx context.Context) ([]TokenPlanModel, error) {
	business, err := c.callCsDataRaw(ctx, apiSupportedModels, map[string]any{
		"input": map[string]any{
			"pageNo":   1,
			"pageSize": 100,
			"edition":  "PERSONAL",
		},
	}, "", "200")
	if err != nil {
		return nil, err
	}

	var parsed struct {
		Data struct {
			List []struct {
				ModelID      string   `json:"modelId"`
				Provider     string   `json:"provider"`
				Name         string   `json:"name"`
				Description  string   `json:"description"`
				Capabilities []string `json:"capabilities"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(business, &parsed); err != nil {
		return nil, fmt.Errorf("decode supported models: %w", err)
	}

	out := make([]TokenPlanModel, 0, len(parsed.Data.List))
	for _, item := range parsed.Data.List {
		if strings.TrimSpace(item.ModelID) == "" {
			continue
		}
		out = append(out, TokenPlanModel{
			ModelID:      item.ModelID,
			Provider:     item.Provider,
			Name:         localizedEnglish(item.Name),
			Description:  localizedEnglish(item.Description),
			Capabilities: item.Capabilities,
		})
	}
	return out, nil
}

func localizedEnglish(raw string) string {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "{") {
		return s
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return s
	}
	if v := strings.TrimSpace(m["en-US"]); v != "" {
		return v
	}
	if v := strings.TrimSpace(m["zh-CN"]); v != "" {
		return v
	}
	for _, v := range m {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return s
}

// PersonalSubscription holds the active Personal Token Plan subscription fields.
type PersonalSubscription struct {
	Active        bool
	InstanceCode  string
	SpecCode      string
	RemainingDays int
	StartTimeMs   int64
	EndTimeMs     int64
	AutoRenew     bool
}

// UsageWindow represents one usage percentage window from /tokenplan/personal/api/v2/usage.
type UsageWindow struct {
	Cycle       string  // "five_hour", "weekly", "monthly"
	Label       string  // "5-Hour Quota", "Weekly Quota", "Monthly Quota"
	UsedRatio   float64 // 0..1
	ResetTimeMs int64
}

// TierQuotaLimits holds optional credit limits per window from /tokenplan/personal/api/v2/quota-config.
type TierQuotaLimits struct {
	FiveHour *float64
	Weekly   *float64
	Monthly  *float64
}

// PersonalQuota aggregates subscription, tier quota limits, and usage windows.
type PersonalQuota struct {
	Subscription PersonalSubscription
	Limits       TierQuotaLimits
	Windows      []UsageWindow
}

// FetchPersonalQuota fetches the user's Personal Token Plan status, quota limits, and usage.
func (c *Client) FetchPersonalQuota(ctx context.Context, oauthToken string) (*PersonalQuota, error) {
	subBusiness, err := c.callCsDataAuthed(ctx, oauthToken, apiSoloSubscription, map[string]any{
		"commodityCode": SoloBuyCommodityCode,
	}, "SUCCESS")
	if err != nil {
		return nil, err
	}

	var subEnv struct {
		Data *struct {
			InstanceCode  string `json:"instanceCode"`
			SpecCode      string `json:"specCode"`
			RemainingDays int    `json:"remainingDays"`
			StartTime     int64  `json:"startTime"`
			EndTime       int64  `json:"endTime"`
			AutoRenewFlag bool   `json:"autoRenewFlag"`
			Status        string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal(subBusiness, &subEnv); err != nil {
		return nil, fmt.Errorf("decode personal subscription: %w", err)
	}

	out := &PersonalQuota{}
	if subEnv.Data == nil || subEnv.Data.Status != "VALID" {
		return out, nil
	}
	out.Subscription = PersonalSubscription{
		Active:        true,
		InstanceCode:  subEnv.Data.InstanceCode,
		SpecCode:      subEnv.Data.SpecCode,
		RemainingDays: subEnv.Data.RemainingDays,
		StartTimeMs:   subEnv.Data.StartTime,
		EndTimeMs:     subEnv.Data.EndTime,
		AutoRenew:     subEnv.Data.AutoRenewFlag,
	}

	// Fetch quota-config (optional, public-capable) and usage concurrently.
	var wg sync.WaitGroup
	var limits TierQuotaLimits
	var windows []UsageWindow
	var usageErr error

	wg.Add(2)
	go func() {
		defer wg.Done()
		raw, err := c.callCsDataAuthed(ctx, oauthToken, apiSoloQuotaConfig, map[string]any{}, "SUCCESS")
		if err != nil {
			// Fall back to unauthenticated quota-config call.
			raw, err = c.callCsDataRaw(ctx, apiSoloQuotaConfig, map[string]any{}, "", "SUCCESS")
			if err != nil {
				return
			}
		}
		var cfgEnv struct {
			Data map[string]struct {
				FiveHour *float64 `json:"five_hour"`
				Weekly   *float64 `json:"weekly"`
				Monthly  *float64 `json:"monthly"`
			} `json:"data"`
		}
		if json.Unmarshal(raw, &cfgEnv) == nil {
			if t, ok := cfgEnv.Data[subEnv.Data.SpecCode]; ok {
				limits = TierQuotaLimits{FiveHour: t.FiveHour, Weekly: t.Weekly, Monthly: t.Monthly}
			}
		}
	}()

	go func() {
		defer wg.Done()
		raw, err := c.callCsDataAuthed(ctx, oauthToken, apiSoloUsage, map[string]any{}, "SUCCESS")
		if err != nil {
			usageErr = err
			return
		}
		windows, usageErr = parseSoloUsage(raw)
	}()

	wg.Wait()
	if usageErr != nil {
		return nil, usageErr
	}
	out.Limits = limits
	out.Windows = windows
	return out, nil
}

func parseSoloUsage(business json.RawMessage) ([]UsageWindow, error) {
	var env struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(business, &env); err != nil {
		return nil, fmt.Errorf("decode personal usage: %w", err)
	}
	if len(env.Data) == 0 {
		return nil, nil
	}

	defs := []struct {
		cycle string
		label string
		pct   string
		reset string
	}{
		{"five_hour", "5-Hour Quota", "per5HourPercentage", "per5HourResetTime"},
		{"weekly", "Weekly Quota", "per1WeekPercentage", "per1WeekResetTime"},
		{"monthly", "Monthly Quota", "per1MonthPercentage", "per1MonthResetTime"},
	}

	var windows []UsageWindow
	for _, d := range defs {
		rawPct, ok := env.Data[d.pct]
		if !ok || strings.TrimSpace(string(rawPct)) == "null" {
			continue
		}
		var ratio float64
		if err := json.Unmarshal(rawPct, &ratio); err != nil {
			continue
		}
		if ratio < 0 {
			ratio = 0
		}
		if ratio > 1 {
			ratio = 1
		}
		var resetMs int64
		if rawReset, ok := env.Data[d.reset]; ok && strings.TrimSpace(string(rawReset)) != "null" {
			_ = json.Unmarshal(rawReset, &resetMs)
		}
		windows = append(windows, UsageWindow{
			Cycle:       d.cycle,
			Label:       d.label,
			UsedRatio:   ratio,
			ResetTimeMs: resetMs,
		})
	}
	return windows, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

// jsonKeysSummary returns a safe nested key outline without exposing any values.
func jsonKeysSummary(raw []byte) string {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return "non-object"
	}
	var walk func(v map[string]any, prefix string) []string
	walk = func(v map[string]any, prefix string) []string {
		var keys []string
		for k, val := range v {
			p := k
			if prefix != "" {
				p = prefix + "." + k
			}
			keys = append(keys, p)
			if sub, ok := val.(map[string]any); ok {
				keys = append(keys, walk(sub, p)...)
			}
		}
		return keys
	}
	return strings.Join(walk(m, ""), ",")
}
