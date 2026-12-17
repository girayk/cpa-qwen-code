package cpa

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/girayk/cpa-qwen-code/internal/pluginapi"
	"github.com/girayk/cpa-qwen-code/internal/qwencloud"
)

//go:embed login.html
var loginPageHTML []byte

const loginSessionTTL = 10 * time.Minute

type loginSession struct {
	mu        sync.Mutex
	state     string
	createdAt time.Time
	expiresAt time.Time

	// Optional QwenCloud OAuth device flow state (Step 2)
	clientID      string
	deviceToken   string
	codeVerifier  string
	oauthToken    string
	oauthRefresh  string
	oauthExpires  string
	oauthUser     qwencloud.UserInfo
	oauthComplete bool

	// Completed credential returned to auth.login.poll
	done     bool
	authData pluginapi.AuthData
	errMsg   string

	server *http.Server
	addr   string
}

func (s *loginSession) closeServer() {
	s.mu.Lock()
	srv := s.server
	s.server = nil
	s.mu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
}

func randomState() string {
	var b [24]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (p *Plugin) startLoginSession() (*loginSession, error) {
	p.sweepLoginSessions()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("bind local login server: %w", err)
	}

	now := time.Now()
	sess := &loginSession{
		state:     randomState(),
		createdAt: now,
		expiresAt: now.Add(loginSessionTTL),
		addr:      ln.Addr().String(),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/logo.png", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(logoPNG)
	})
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !validState(sess.state, r.URL.Query().Get("state")) {
			http.Error(w, "invalid or expired login state", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(loginPageHTML)
	})

	mux.HandleFunc("/api/oauth/start", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		if !validState(sess.state, r.URL.Query().Get("state")) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "invalid state"})
			return
		}
		sess.mu.Lock()
		cid := sess.clientID
		sess.mu.Unlock()

		initResp, err := p.qwenClient().StartDeviceFlow(r.Context(), cid)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		sess.mu.Lock()
		sess.clientID = initResp.ClientID
		sess.deviceToken = initResp.Token
		sess.codeVerifier = initResp.CodeVerifier
		sess.oauthComplete = false
		sess.mu.Unlock()

		writeJSON(w, http.StatusOK, map[string]any{
			"verification_url": initResp.VerificationURL,
			"expires_in":       initResp.ExpiresIn,
			"interval":         initResp.Interval,
		})
	})

	pollOAuthOnce := func(ctx context.Context) (string, qwencloud.UserInfo, error) {
		sess.mu.Lock()
		if sess.oauthComplete {
			user := sess.oauthUser
			sess.mu.Unlock()
			return "complete", user, nil
		}
		cid, dtok, verifier := sess.clientID, sess.deviceToken, sess.codeVerifier
		sess.mu.Unlock()

		if cid == "" || dtok == "" {
			return "not_started", qwencloud.UserInfo{}, nil
		}
		pollResp, err := p.qwenClient().PollDeviceFlow(ctx, cid, dtok, verifier)
		if err != nil {
			return "", qwencloud.UserInfo{}, err
		}
		if pollResp.Status == "complete" && pollResp.AccessToken != "" {
			user := pollResp.User
			if user.Email == "" && user.AliyunID == "" {
				if info, infoErr := p.qwenClient().GetAccountInfo(ctx, pollResp.AccessToken); infoErr == nil {
					user = info
				}
			}
			sess.mu.Lock()
			sess.oauthToken = pollResp.AccessToken
			sess.oauthRefresh = pollResp.RefreshToken
			sess.oauthExpires = pollResp.ExpiresAt
			sess.oauthUser = user
			sess.oauthComplete = true
			sess.mu.Unlock()
			return "complete", user, nil
		}
		return pollResp.Status, qwencloud.UserInfo{}, nil
	}

	mux.HandleFunc("/api/oauth/poll", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		if !validState(sess.state, r.URL.Query().Get("state")) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "invalid state"})
			return
		}
		status, user, err := pollOAuthOnce(r.Context())
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		if status == "not_started" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "device flow not started"})
			return
		}
		if status == "complete" {
			writeJSON(w, http.StatusOK, map[string]any{"status": "complete", "user": user})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": status})
	})

	mux.HandleFunc("/api/save", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}
		if !validState(sess.state, r.URL.Query().Get("state")) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "invalid state"})
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to read body"})
			return
		}
		var in struct {
			APIKey  string `json:"api_key"`
			Label   string `json:"label"`
			BaseURL string `json:"base_url"`
		}
		if err := json.Unmarshal(body, &in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
			return
		}
		if err := validateAPIKey(in.APIKey); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}

		baseURL := strings.TrimSpace(in.BaseURL)
		if baseURL != "" && !strings.HasPrefix(baseURL, "https://") && !strings.HasPrefix(baseURL, "http://127.0.0.1") && !strings.HasPrefix(baseURL, "http://localhost") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "custom base URL must use https:// (or localhost)"})
			return
		}

		// If the user started OAuth and clicked Save immediately after approving in the
		// other tab (before the browser's poll timer fired), run one final synchronous poll.
		oauthStatus := "not_started"
		sess.mu.Lock()
		hasDeviceFlow := sess.deviceToken != "" && !sess.oauthComplete
		alreadyComplete := sess.oauthComplete
		sess.mu.Unlock()
		if alreadyComplete {
			oauthStatus = "complete"
		} else if hasDeviceFlow {
			pollCtx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
			st, _, pollErr := pollOAuthOnce(pollCtx)
			cancel()
			if pollErr != nil {
				oauthStatus = "error: " + pollErr.Error()
			} else if st != "" {
				oauthStatus = st
			}
		}

		sess.mu.Lock()
		doc := &credentialDoc{
			Type:              ProviderID,
			APIKey:            in.APIKey,
			BaseURL:           baseURL,
			Region:            p.Config().Region,
			Label:             strings.TrimSpace(in.Label),
			OAuthAccessToken:  sess.oauthToken,
			OAuthRefreshToken: sess.oauthRefresh,
			OAuthExpiresAt:    sess.oauthExpires,
			OAuthClientID:     sess.clientID,
			Email:             sess.oauthUser.Email,
			AliyunID:          sess.oauthUser.AliyunID,
			UpdatedAt:         time.Now().UTC().Format(time.RFC3339),
		}
		sess.mu.Unlock()

		authData, err := doc.toAuthData("")
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}

		sess.mu.Lock()
		sess.authData = authData
		sess.done = true
		sess.mu.Unlock()

		writeJSON(w, http.StatusOK, map[string]any{
			"ok":              true,
			"id":              authData.ID,
			"label":           authData.Label,
			"plan_type":       doc.PlanType,
			"base_url":        doc.BaseURL,
			"oauth_connected": doc.hasOAuth(),
			"oauth_status":    oauthStatus,
		})
	})

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	sess.server = srv

	p.loginMu.Lock()
	p.logins[sess.state] = sess
	p.loginMu.Unlock()

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			sess.mu.Lock()
			sess.errMsg = err.Error()
			sess.mu.Unlock()
		}
	}()

	time.AfterFunc(loginSessionTTL, func() {
		p.removeLoginSession(sess.state)
	})

	return sess, nil
}

func (p *Plugin) removeLoginSession(state string) {
	p.loginMu.Lock()
	sess := p.logins[state]
	delete(p.logins, state)
	p.loginMu.Unlock()
	if sess != nil {
		sess.closeServer()
	}
}

func (p *Plugin) sweepLoginSessions() {
	now := time.Now()
	var expired []*loginSession
	p.loginMu.Lock()
	for k, s := range p.logins {
		if now.After(s.expiresAt) {
			expired = append(expired, s)
			delete(p.logins, k)
		}
	}
	p.loginMu.Unlock()
	for _, s := range expired {
		s.closeServer()
	}
}

func (p *Plugin) closeAllLoginSessions() {
	p.loginMu.Lock()
	all := make([]*loginSession, 0, len(p.logins))
	for k, s := range p.logins {
		all = append(all, s)
		delete(p.logins, k)
	}
	p.loginMu.Unlock()
	for _, s := range all {
		s.closeServer()
	}
}

func validState(expected, got string) bool {
	if expected == "" || len(expected) != len(got) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(got)) == 1
}
