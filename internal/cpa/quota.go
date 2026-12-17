package cpa

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"time"

	"github.com/girayk/cpa-qwen-code/internal/pluginabi"
	"github.com/girayk/cpa-qwen-code/internal/pluginapi"
	"github.com/girayk/cpa-qwen-code/internal/qwencloud"
)

func (p *Plugin) handleQuotaIdentifier() (any, error) {
	return rpcIdentifierResponse{
		Identifier:          ProviderID,
		Identifiers:         []string{ProviderID},
		CredentialProviders: []string{ProviderID},
	}, nil
}

func (p *Plugin) handleQuotaDescribe() (any, error) {
	return pluginapi.QuotaDescribeResponse{
		SupportedProviders: []string{ProviderID},
		DisplayName:        "QwenCloud Token Plan",
		SupportsReset:      false,
	}, nil
}

func (p *Plugin) handleQuotaFetch(raw []byte) (any, error) {
	var req pluginapi.QuotaFetchRequest
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, fmt.Errorf("decode quota.fetch: %w", err)
		}
	}

	doc, err := parseCredential(req.StorageJSON)
	if err != nil {
		return nil, pluginabi.NewError("invalid_credential", err.Error(), http.StatusBadRequest)
	}

	if !doc.hasOAuth() {
		return nil, pluginabi.NewError(
			"oauth_required",
			"QwenCloud API keys are inference-only. To see real quota, click Login → QwenCloud, paste the same API key, and click 'Connect QwenCloud Account (for Quota)'.",
			http.StatusUnauthorized,
		)
	}
	if doc.isOAuthExpired() {
		return nil, pluginabi.NewError(
			"oauth_expired",
			"QwenCloud OAuth session expired (inference still works via API key). Click Login → QwenCloud with the same API key to reconnect quota tracking.",
			http.StatusUnauthorized,
		)
	}

	ctx, cancel := context.WithTimeout(p.ctx, 25*time.Second)
	defer cancel()

	pq, err := p.qwenClient().FetchPersonalQuota(ctx, doc.OAuthAccessToken)
	if err != nil {
		if errors.Is(err, qwencloud.ErrCsDataAuth) {
			return nil, pluginabi.NewError(
				"oauth_expired",
				"QwenCloud rejected the OAuth token (inference still works via API key). Re-link via Login → QwenCloud with the same API key.",
				http.StatusUnauthorized,
			)
		}
		return nil, pluginabi.NewError("quota_fetch_failed", err.Error(), http.StatusBadGateway)
	}

	return formatPersonalQuota(pq), nil
}

func formatPersonalQuota(pq *qwencloud.PersonalQuota) pluginapi.QuotaFetchResponse {
	if pq == nil || !pq.Subscription.Active {
		return pluginapi.QuotaFetchResponse{
			Subscription: &pluginapi.QuotaSubscription{
				Plan: "No Active Personal Token Plan",
			},
		}
	}

	tierName := qwencloud.TierDisplayName(pq.Subscription.SpecCode)
	buckets := make([]pluginapi.QuotaBucket, 0, len(pq.Windows))
	for _, w := range pq.Windows {
		rem := math.Round((1.0-w.UsedRatio)*10000) / 10000
		if rem < 0 {
			rem = 0
		}
		if rem > 1 {
			rem = 1
		}
		resetStr := ""
		if w.ResetTimeMs > 0 {
			resetStr = time.UnixMilli(w.ResetTimeMs).UTC().Format(time.RFC3339)
		}

		var limitPtr *float64
		switch w.Cycle {
		case "five_hour":
			limitPtr = pq.Limits.FiveHour
		case "weekly":
			limitPtr = pq.Limits.Weekly
		case "monthly":
			limitPtr = pq.Limits.Monthly
		}

		var desc string
		if limitPtr != nil && *limitPtr > 0 {
			remCredits := *limitPtr * rem
			desc = fmt.Sprintf("%.1f%% left · %.0f / %.0f credits", rem*100, remCredits, *limitPtr)
		} else {
			desc = fmt.Sprintf("%.1f%% left (%.1f%% used)", rem*100, w.UsedRatio*100)
		}

		buckets = append(buckets, pluginapi.QuotaBucket{
			Window:            w.Label,
			RemainingFraction: rem,
			ResetTime:         resetStr,
			Description:       desc,
		})
	}

	var summary []pluginapi.QuotaMetric
	if pq.Subscription.RemainingDays >= 0 && pq.Subscription.EndTimeMs > 0 {
		summary = append(summary, pluginapi.QuotaMetric{
			Key:    "remaining_days",
			Label:  "Plan Days Left",
			Value:  float64(pq.Subscription.RemainingDays),
			Unit:   "days",
			Format: "number",
		})
	}

	var groups []pluginapi.QuotaGroup
	if len(buckets) > 0 {
		groups = []pluginapi.QuotaGroup{{Buckets: buckets}}
	}

	return pluginapi.QuotaFetchResponse{
		Subscription: &pluginapi.QuotaSubscription{
			Plan:     "Token Plan Personal",
			TierName: tierName,
			TierID:   pq.Subscription.SpecCode,
		},
		Summary: summary,
		Groups:  groups,
	}
}
