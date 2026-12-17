package cpa

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/girayk/cpa-qwen-code/internal/pluginabi"
	"github.com/girayk/cpa-qwen-code/internal/pluginapi"
	"github.com/girayk/cpa-qwen-code/internal/qwencloud"
)

func TestResolveChatCompletionsURL(t *testing.T) {
	cfg := DefaultPluginConfig()

	tp := &credentialDoc{APIKey: "sk-sp-1234567890"}
	if got := ResolveChatCompletionsURL(tp, cfg); got != qwencloud.DefaultTokenPlanEndpoint+"/compatible-mode/v1/chat/completions" {
		t.Fatalf("token plan URL = %s", got)
	}

	payg := &credentialDoc{APIKey: "sk-1234567890"}
	if got := ResolveChatCompletionsURL(payg, cfg); got != qwencloud.DefaultDashScopeEndpoint+"/compatible-mode/v1/chat/completions" {
		t.Fatalf("payg URL = %s", got)
	}

	cfg.BaseURL = "https://custom.example.com/compatible-mode/v1/"
	if got := ResolveChatCompletionsURL(tp, cfg); got != "https://custom.example.com/compatible-mode/v1/chat/completions" {
		t.Fatalf("override URL = %s", got)
	}
}

func TestLoginFlowAPIKeyAndOptionalOAuth(t *testing.T) {
	mockQwen := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cli/device/code":
			_, _ = w.Write([]byte(`{"Success":true,"Data":{"Token":"dt-1","VerificationUrl":"https://t.qwencloud.com/verify","ExpiresIn":300,"Interval":1}}`))
		case "/cli/device/token":
			_, _ = w.Write([]byte(`{"Success":true,"Data":{"Status":"complete","Credentials":{"AccessToken":"oat-xyz","ExpireTime":"2030-01-01T00:00:00Z","User":{"Email":"dev@example.com","AliyunId":"u-42"}}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockQwen.Close()

	p := NewPlugin(nil)
	defer func() { _, _ = p.HandleMethod(pluginabi.MethodPluginShutdown, nil) }()
	p.qwen.AuthEndpoint = mockQwen.URL
	p.qwen.APIEndpoint = mockQwen.URL

	startAny, err := p.HandleMethod(pluginabi.MethodAuthLoginStart, []byte(`{"Provider":"qwencloud"}`))
	if err != nil {
		t.Fatalf("StartLogin: %v", err)
	}
	start := startAny.(pluginapi.AuthLoginStartResponse)
	u, err := url.Parse(start.URL)
	if err != nil {
		t.Fatalf("parse login URL: %v", err)
	}
	if !strings.HasPrefix(u.Host, "127.0.0.1:") {
		t.Fatalf("expected loopback login URL, got %s", start.URL)
	}
	state := u.Query().Get("state")

	// Pending before submit
	pollReq, _ := json.Marshal(pluginapi.AuthLoginPollRequest{Provider: ProviderID, State: state})
	pollAny, err := p.HandleMethod(pluginabi.MethodAuthLoginPoll, pollReq)
	if err != nil || pollAny.(pluginapi.AuthLoginPollResponse).Status != pluginapi.AuthLoginStatusPending {
		t.Fatalf("expected pending, got %+v, %v", pollAny, err)
	}

	// Wrong state rejected
	badResp, err := http.Get("http://" + u.Host + "/login?state=wrong")
	if err != nil || badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for bad state, got %v %v", badResp, err)
	}
	badResp.Body.Close()

	// Step 2: OAuth start (do NOT call /api/oauth/poll manually; /api/save must sync-poll it)
	r1, err := http.Post("http://"+u.Host+"/api/oauth/start?state="+state, "application/json", nil)
	if err != nil || r1.StatusCode != http.StatusOK {
		t.Fatalf("oauth start failed: %v %v", r1, err)
	}
	r1.Body.Close()

	// Step 1: Save API key immediately after approval
	saveResp, err := http.Post("http://"+u.Host+"/api/save?state="+state, "application/json",
		strings.NewReader(`{"api_key":"sk-sp-testkey1234567890","label":"My Plan"}`))
	if err != nil || saveResp.StatusCode != http.StatusOK {
		t.Fatalf("save failed: %v %v", saveResp, err)
	}
	saveResp.Body.Close()

	pollAny, err = p.HandleMethod(pluginabi.MethodAuthLoginPoll, pollReq)
	if err != nil {
		t.Fatalf("PollLogin: %v", err)
	}
	poll := pollAny.(pluginapi.AuthLoginPollResponse)
	if poll.Status != pluginapi.AuthLoginStatusSuccess {
		t.Fatalf("expected success, got %+v", poll)
	}
	if poll.Auth.Label != "My Plan" || poll.Auth.Provider != ProviderID {
		t.Fatalf("unexpected auth data: %+v", poll.Auth)
	}

	// AuthParse round-trip
	parseReq, _ := json.Marshal(pluginapi.AuthParseRequest{
		FileName: poll.Auth.FileName,
		RawJSON:  poll.Auth.StorageJSON,
	})
	parseAny, err := p.HandleMethod(pluginabi.MethodAuthParse, parseReq)
	if err != nil {
		t.Fatalf("ParseAuth: %v", err)
	}
	pr := parseAny.(pluginapi.AuthParseResponse)
	if !pr.Handled || pr.Auth.Metadata["oauth_connected"] != true || pr.Auth.Metadata["plan_type"] != "token_plan" {
		t.Fatalf("unexpected parse result: %+v", pr)
	}
}

func TestExecutorNonStreamAndStream(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-sp-abcdef123456" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/compatible-mode/v1/chat/completions" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		if !bytes.Contains(body, []byte(`"model":"qwen4-max"`)) {
			t.Errorf("expected stripped model qwen4-max in %s", body)
		}
		if bytes.Contains(body, []byte(`"stream":true`)) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"id\":\"1\",\"model\":\"upstream-alias\"}\n\ndata: [DONE]\n\n"))
			return
		}
		if !bytes.Contains(body, []byte(`"temperature":1.0`)) {
			t.Errorf("expected integer temperature converted to 1.0 in %s", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"1","model":"upstream-alias","choices":[]}`))
	}))
	defer upstream.Close()

	var mu sync.Mutex
	var chunks []string
	closed := make(chan struct{})
	p := NewPlugin(func(method string, payload []byte) ([]byte, error) {
		if method == pluginabi.MethodHostStreamEmit {
			var m struct {
				Payload []byte `json:"payload"`
			}
			_ = json.Unmarshal(payload, &m)
			mu.Lock()
			chunks = append(chunks, string(m.Payload))
			mu.Unlock()
		}
		if method == pluginabi.MethodHostStreamClose {
			close(closed)
		}
		return []byte(`{"ok":true}`), nil
	})
	defer func() { _, _ = p.HandleMethod(pluginabi.MethodPluginShutdown, nil) }()

	regPayload, _ := json.Marshal(map[string]any{
		"config_yaml": []byte("model_prefix: qwencloud\nbase_url: " + upstream.URL + "\n"),
	})
	if _, err := p.HandleMethod(pluginabi.MethodPluginRegister, regPayload); err != nil {
		t.Fatalf("register: %v", err)
	}

	storage, _ := json.Marshal(credentialDoc{Type: ProviderID, APIKey: "sk-sp-abcdef123456"})

	// Non-streaming
	execReq, _ := json.Marshal(pluginapi.ExecutorRequest{
		Model:       "qwencloud/qwen4-max",
		Payload:     []byte(`{"model":"qwencloud/qwen4-max","temperature":1,"messages":[{"role":"user","content":"hi"}]}`),
		StorageJSON: storage,
	})
	resAny, err := p.HandleMethod(pluginabi.MethodExecutorExecute, execReq)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	res := resAny.(pluginapi.ExecutorResponse)
	if !bytes.Contains(res.Payload, []byte(`"model":"qwen4-max"`)) {
		t.Fatalf("expected normalized model in response: %s", res.Payload)
	}

	// Streaming
	streamReq, _ := json.Marshal(rpcExecutorRequest{
		ExecutorRequest: pluginapi.ExecutorRequest{
			Model:       "qwencloud/qwen4-max",
			Stream:      true,
			Payload:     []byte(`{"model":"qwencloud/qwen4-max","messages":[]}`),
			StorageJSON: storage,
		},
		StreamID: "s-1",
	})
	if _, err := p.HandleMethod(pluginabi.MethodExecutorExecuteStream, streamReq); err != nil {
		t.Fatalf("execute_stream: %v", err)
	}
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for stream close")
	}
	mu.Lock()
	joined := strings.Join(chunks, "")
	mu.Unlock()
	if !strings.Contains(joined, `"model":"qwen4-max"`) || !strings.Contains(joined, "[DONE]") {
		t.Fatalf("unexpected stream output: %q", joined)
	}
}

func TestQuotaWithoutOAuthReturnsHelpfulError(t *testing.T) {
	p := NewPlugin(nil)
	storage, _ := json.Marshal(credentialDoc{Type: ProviderID, APIKey: "sk-sp-abcdef123456"})
	req, _ := json.Marshal(pluginapi.QuotaFetchRequest{Provider: ProviderID, StorageJSON: storage})
	_, err := p.HandleMethod(pluginabi.MethodQuotaFetch, req)
	if err == nil || !strings.Contains(err.Error(), "Connect QwenCloud Account") {
		t.Fatalf("expected helpful oauth_required error, got %v", err)
	}
}

func TestFormatPersonalQuota(t *testing.T) {
	weeklyLimit := 1000.0
	resp := formatPersonalQuota(&qwencloud.PersonalQuota{
		Subscription: qwencloud.PersonalSubscription{
			Active:        true,
			SpecCode:      "standard",
			RemainingDays: 12,
			EndTimeMs:     1900000000000,
		},
		Limits: qwencloud.TierQuotaLimits{Weekly: &weeklyLimit},
		Windows: []qwencloud.UsageWindow{
			{Cycle: "weekly", Label: "Weekly Quota", UsedRatio: 0.4, ResetTimeMs: 1800000000000},
		},
	})
	if resp.Subscription == nil || resp.Subscription.TierName != "Standard" {
		t.Fatalf("unexpected subscription: %+v", resp.Subscription)
	}
	if len(resp.Groups) != 1 || len(resp.Groups[0].Buckets) != 1 {
		t.Fatalf("unexpected groups: %+v", resp.Groups)
	}
	b := resp.Groups[0].Buckets[0]
	if b.RemainingFraction != 0.6 || !strings.Contains(b.Description, "600 / 1000 credits") {
		t.Fatalf("unexpected bucket: %+v", b)
	}
}
