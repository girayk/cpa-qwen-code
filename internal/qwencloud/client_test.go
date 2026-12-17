package qwencloud

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func csDataEnvelope(t *testing.T, business any) string {
	t.Helper()
	b, err := json.Marshal(business)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]any{
		"code":            "200",
		"successResponse": true,
		"data": map[string]any{
			"success":   true,
			"errorCode": "",
			"DataV2": map[string]any{
				"ret":  []string{"SUCCESS::ok"},
				"data": json.RawMessage(b),
			},
		},
	}
	out, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestDeviceFlowAndAccountInfo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cli/device/code":
			if r.URL.Query().Get("code_challenge_method") != "S256" {
				t.Errorf("expected S256, got %s", r.URL.Query().Get("code_challenge_method"))
			}
			_, _ = w.Write([]byte(`{"Success":true,"Data":{"Token":"dev-tok","VerificationUrl":"https://t.qwencloud.com/v?c=1","ExpiresIn":300,"Interval":2}}`))
		case "/cli/device/token":
			if r.URL.Query().Get("token") != "dev-tok" || r.URL.Query().Get("code_verifier") == "" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"Success":true,"Data":{"Status":"complete","Credentials":{"AccessToken":"oat-123","ExpireTime":"2030-01-01T00:00:00Z","User":{"Email":"u@example.com","AliyunId":"ali-1"}}}}`))
		case "/api/account/info.json":
			if r.Header.Get("Authorization") != "Bearer oat-123" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"data":{"aliyunId":"ali-1","email":"u@example.com"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient()
	c.AuthEndpoint = srv.URL
	c.APIEndpoint = srv.URL

	initResp, err := c.StartDeviceFlow(context.Background(), "")
	if err != nil {
		t.Fatalf("StartDeviceFlow: %v", err)
	}
	if initResp.Token != "dev-tok" || initResp.Interval != 2 {
		t.Fatalf("unexpected init: %+v", initResp)
	}

	pollResp, err := c.PollDeviceFlow(context.Background(), initResp.ClientID, initResp.Token, initResp.CodeVerifier)
	if err != nil {
		t.Fatalf("PollDeviceFlow: %v", err)
	}
	if pollResp.Status != "complete" || pollResp.AccessToken != "oat-123" || pollResp.User.Email != "u@example.com" {
		t.Fatalf("unexpected poll: %+v", pollResp)
	}

	info, err := c.GetAccountInfo(context.Background(), "oat-123")
	if err != nil || info.AliyunID != "ali-1" {
		t.Fatalf("GetAccountInfo: %+v, %v", info, err)
	}
}

func TestListModelsAndPersonalQuota(t *testing.T) {
	var genCount atomic.Int32
	var usageCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/data/v2/api.json" {
			if r.Header.Get("Authorization") != "Bearer oauth-root" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			n := genCount.Add(1)
			tok := "cs-tok-1"
			if n > 1 {
				tok = "cs-tok-2"
			}
			_, _ = w.Write([]byte(`{"code":"200","data":{"cliAccessToken":"` + tok + `"}}`))
			return
		}
		if r.URL.Path == "/cli/api.json" {
			api := r.URL.Query().Get("api")
			switch api {
			case apiSupportedModels:
				_, _ = w.Write([]byte(csDataEnvelope(t, map[string]any{
					"code":    "200",
					"success": true,
					"data": map[string]any{
						"list": []map[string]any{
							{"modelId": "qwen4-max", "provider": "qwen", "name": `{"en-US":"Qwen4-Max"}`, "capabilities": []string{"TG", "VU", "Reasoning"}},
							{"modelId": "wan3.0-video", "provider": "wan", "name": "Wan", "capabilities": []string{"VG"}},
						},
					},
				})))
			case apiSoloSubscription:
				if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer cs-tok-") {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				_, _ = w.Write([]byte(csDataEnvelope(t, map[string]any{
					"code":    "SUCCESS",
					"success": true,
					"data": map[string]any{
						"instanceCode":  "inst-1",
						"specCode":      "pro",
						"remainingDays": 18,
						"startTime":     1700000000000,
						"endTime":       1900000000000,
						"autoRenewFlag": true,
						"status":        "VALID",
					},
				})))
			case apiSoloQuotaConfig:
				_, _ = w.Write([]byte(csDataEnvelope(t, map[string]any{
					"code":    "SUCCESS",
					"success": true,
					"data": map[string]any{
						"pro": map[string]any{"weekly": 1000, "monthly": 4000},
					},
				})))
			case apiSoloUsage:
				// Simulate a single transient 302 redirect on the first attempt.
				if usageCalls.Add(1) == 1 {
					w.Header().Set("Location", "https://example.invalid/error")
					w.WriteHeader(http.StatusFound)
					return
				}
				_, _ = w.Write([]byte(csDataEnvelope(t, map[string]any{
					"code":    "SUCCESS",
					"success": true,
					"data": map[string]any{
						"per1WeekPercentage": 0.25,
						"per1WeekResetTime":  1800000000000,
					},
				})))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := NewClient()
	c.APIEndpoint = srv.URL
	c.CsDataEndpoint = srv.URL

	models, err := c.ListPersonalTokenPlanModels(context.Background())
	if err != nil {
		t.Fatalf("ListPersonalTokenPlanModels: %v", err)
	}
	if len(models) != 2 || models[0].Name != "Qwen4-Max" {
		t.Fatalf("unexpected models: %+v", models)
	}

	pq, err := c.FetchPersonalQuota(context.Background(), "oauth-root")
	if err != nil {
		t.Fatalf("FetchPersonalQuota: %v", err)
	}
	if !pq.Subscription.Active || pq.Subscription.SpecCode != "pro" || pq.Subscription.RemainingDays != 18 {
		t.Fatalf("unexpected subscription: %+v", pq.Subscription)
	}
	if pq.Limits.Weekly == nil || *pq.Limits.Weekly != 1000 {
		t.Fatalf("unexpected limits: %+v", pq.Limits)
	}
	if len(pq.Windows) != 1 || pq.Windows[0].Cycle != "weekly" || pq.Windows[0].UsedRatio != 0.25 {
		t.Fatalf("unexpected windows: %+v", pq.Windows)
	}
	if genCount.Load() != 1 {
		t.Fatalf("expected derived cs-data token to be cached (1 call), got %d", genCount.Load())
	}
}
