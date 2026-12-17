package cpa

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/girayk/cpa-qwen-code/internal/pluginapi"
)

func (p *Plugin) handleAuthLoginStart(raw []byte) (any, error) {
	var req pluginapi.AuthLoginStartRequest
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &req)
	}

	sess, err := p.startLoginSession()
	if err != nil {
		return nil, err
	}

	loginURL := fmt.Sprintf("http://%s/login?state=%s", sess.addr, sess.state)
	return pluginapi.AuthLoginStartResponse{
		Provider:  ProviderID,
		URL:       loginURL,
		State:     sess.state,
		ExpiresAt: sess.expiresAt,
	}, nil
}

func (p *Plugin) handleAuthLoginPoll(raw []byte) (any, error) {
	var req pluginapi.AuthLoginPollRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, fmt.Errorf("decode auth.login.poll: %w", err)
	}

	p.loginMu.Lock()
	sess := p.logins[req.State]
	p.loginMu.Unlock()

	if sess == nil {
		return pluginapi.AuthLoginPollResponse{
			Status:  pluginapi.AuthLoginStatusError,
			Message: "Login session expired. Please start login again.",
		}, nil
	}

	if time.Now().After(sess.expiresAt) {
		p.removeLoginSession(req.State)
		return pluginapi.AuthLoginPollResponse{
			Status:  pluginapi.AuthLoginStatusError,
			Message: "Login session timed out (10 minutes). Please try again.",
		}, nil
	}

	sess.mu.Lock()
	done := sess.done
	authData := sess.authData
	errMsg := sess.errMsg
	sess.mu.Unlock()

	if errMsg != "" {
		p.removeLoginSession(req.State)
		return pluginapi.AuthLoginPollResponse{
			Status:  pluginapi.AuthLoginStatusError,
			Message: errMsg,
		}, nil
	}

	if !done {
		return pluginapi.AuthLoginPollResponse{
			Status:  pluginapi.AuthLoginStatusPending,
			Message: "Waiting for API key submission in browser",
		}, nil
	}

	// Keep the loopback server alive briefly so the browser finishes reading /api/save.
	time.AfterFunc(2*time.Second, func() {
		p.removeLoginSession(req.State)
	})

	return pluginapi.AuthLoginPollResponse{
		Status: pluginapi.AuthLoginStatusSuccess,
		Auth:   authData,
	}, nil
}

func (p *Plugin) handleAuthParse(raw []byte) (any, error) {
	var req pluginapi.AuthParseRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, fmt.Errorf("decode auth.parse: %w", err)
	}
	if len(req.RawJSON) == 0 {
		return pluginapi.AuthParseResponse{Handled: false}, nil
	}

	var probe struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(req.RawJSON, &probe); err != nil {
		return pluginapi.AuthParseResponse{Handled: false}, nil
	}

	baseName := ""
	if rawName := firstNonEmpty(req.FileName, req.Path); rawName != "" {
		baseName = filepath.Base(rawName)
	}
	if !strings.EqualFold(probe.Type, ProviderID) && !strings.HasPrefix(strings.ToLower(baseName), ProviderID+"-") {
		return pluginapi.AuthParseResponse{Handled: false}, nil
	}

	doc, err := parseCredential(req.RawJSON)
	if err != nil {
		return pluginapi.AuthParseResponse{Handled: false}, nil
	}

	authData, err := doc.toAuthData(baseName)
	if err != nil {
		return nil, err
	}
	return pluginapi.AuthParseResponse{Handled: true, Auth: authData}, nil
}

func (p *Plugin) handleAuthRefresh(raw []byte) (any, error) {
	var req pluginapi.AuthRefreshRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, fmt.Errorf("decode auth.refresh: %w", err)
	}
	doc, err := parseCredential(req.StorageJSON)
	if err != nil {
		return nil, err
	}
	// QwenCloud CLI's device-flow auth endpoint does not expose a refresh_token grant,
	// while the API key itself does not expire. Keep the credential healthy so inference
	// continues uninterrupted; quota fetches prompt re-login only if OAuth expires.
	doc.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	authData, err := doc.toAuthData(firstNonEmpty(req.AuthID))
	if err != nil {
		return nil, err
	}
	next := time.Now().Add(12 * time.Hour)
	authData.NextRefreshAfter = next
	return pluginapi.AuthRefreshResponse{Auth: authData, NextRefreshAfter: next}, nil
}
