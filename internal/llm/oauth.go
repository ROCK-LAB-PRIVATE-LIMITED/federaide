/*
 * FEDERaiDE-Lite is a TUI agent harness that runs (almost) everywhere.
 * Copyright (C) 2026-2027  ROCK LAB PRIVATE LIMITED
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published
 * by the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package llm

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
	"github.com/rock-lab/fedlite/internal/worker"
)

const (
	ChatGPTClientID           = "app_EMoamEEZ73f0CkXaXp7hrann"
	ChatGPTAuthorizeURL       = "https://auth.openai.com/oauth/authorize"
	ChatGPTTokenURL           = "https://auth.openai.com/oauth/token"
	ChatGPTDeviceCodeURL      = "https://auth.openai.com/api/accounts/deviceauth/usercode"
	ChatGPTDeviceTokenURL     = "https://auth.openai.com/api/accounts/deviceauth/token"
	ChatGPTDeviceRedirectURI  = "https://auth.openai.com/deviceauth/callback"
	ChatGPTClaimsNamespace    = "https://api.openai.com/auth"
	ChatGPTCodexBaseURL       = "https://chatgpt.com/backend-api/codex"
	ChatGPTCodexResponsesURL  = ChatGPTCodexBaseURL + "/responses"
	ChatGPTOAuthMarkerKey     = "CHATGPT_OAUTH_ACTIVE"
	chatgptTokenChunkCountKey = "chatgpt_token_chunk_count"
	chatgptTokenChunkPrefix   = "chatgpt_token_chunk_"
	chatgptTokenKey           = "chatgpt_oauth_token"
)

type ChatGPTToken struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresAt    time.Time `json:"expires_at"`
	AccountID    string    `json:"account_id,omitempty"`
	PlanType     string    `json:"plan_type,omitempty"`
	UserID       string    `json:"user_id,omitempty"`
}

func (t ChatGPTToken) IsExpired() bool {
	return time.Now().UTC().After(t.ExpiresAt.Add(-5 * time.Minute))
}

var preferDeviceOAuth atomic.Bool

func SetPreferDeviceOAuth(v bool) {
	preferDeviceOAuth.Store(v)
}

func IsChatGPTOAuthAgent(agent config.AgentConfig) bool {
	baseURL := agent.BaseURL
	if agent.UseBackup && strings.TrimSpace(agent.BackupModel) != "" && strings.TrimSpace(agent.BackupBaseURL) != "" {
		baseURL = agent.BackupBaseURL
	}
	u := strings.ToLower(baseURL)
	return strings.Contains(u, "chatgpt.com") || strings.Contains(u, "oauth")
}

type OAuthTokenStore struct {
	mu sync.Mutex
	ks *config.Keystore
}

func NewOAuthTokenStore(ks *config.Keystore) *OAuthTokenStore {
	return &OAuthTokenStore{ks: ks}
}

// HasSession is a local check for endpoint selection and settings. Never
// refresh over the network on the UI thread or expose the bearer token as an
// agent API key. Actual requests still validate and refresh through GetToken.
func (s *OAuthTokenStore) HasSession() bool {
	if s == nil || s.ks == nil {
		return false
	}
	raw, err := s.ks.GetSecret(chatgptTokenKey)
	defer clear(raw)
	if err != nil {
		return false
	}
	var tok ChatGPTToken
	return json.Unmarshal(raw, &tok) == nil && tok.AccessToken != "" && (!tok.IsExpired() || tok.RefreshToken != "")
}

func (s *OAuthTokenStore) HasValidToken(ctx context.Context) bool {
	tok, err := s.GetToken(ctx)
	return err == nil && tok.AccessToken != ""
}

func (s *OAuthTokenStore) GetToken(ctx context.Context) (ChatGPTToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	raw, err := s.ks.Get(chatgptTokenKey)
	if errors.Is(err, config.ErrSecretNotFound) {
		raw, err = s.ks.MigrateLegacySecret(chatgptTokenKey, chatgptTokenChunkCountKey, chatgptTokenChunkPrefix, "")
	}
	if err != nil || raw == "" {
		return ChatGPTToken{}, errors.New("no ChatGPT OAuth token found in keyring")
	}
	var tok ChatGPTToken
	if err := json.Unmarshal([]byte(raw), &tok); err != nil {
		return ChatGPTToken{}, err
	}
	if tok.IsExpired() {
		defer BeginActivity(ctx, "oauth_refresh")()
		refreshed, err := s.refreshToken(ctx, tok)
		if err != nil {
			_ = s.clearLocked()
			return ChatGPTToken{}, fmt.Errorf("failed to refresh ChatGPT OAuth token: %w", err)
		}
		if saveErr := s.saveLocked(refreshed); saveErr != nil {
			return ChatGPTToken{}, saveErr
		}
		tok = refreshed
	}
	return tok, nil
}

func (s *OAuthTokenStore) SaveToken(tok ChatGPTToken) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked(tok)
}

func (s *OAuthTokenStore) clearLocked() error {
	if err := s.ks.RemoveLegacySecret(chatgptTokenChunkCountKey, chatgptTokenChunkPrefix, ""); err != nil {
		return err
	}
	return s.ks.Delete(chatgptTokenKey)
}

func (s *OAuthTokenStore) saveLocked(tok ChatGPTToken) error {
	b, err := json.Marshal(tok)
	if err != nil {
		return err
	}
	if err := s.ks.Set(chatgptTokenKey, string(b)); err != nil {
		return err
	}
	_ = s.ks.RemoveLegacySecret(chatgptTokenChunkCountKey, chatgptTokenChunkPrefix, "")
	return nil
}

func (s *OAuthTokenStore) refreshToken(ctx context.Context, tok ChatGPTToken) (ChatGPTToken, error) {
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", tok.RefreshToken)
	form.Set("client_id", ChatGPTClientID)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ChatGPTTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return ChatGPTToken{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return ChatGPTToken{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return ChatGPTToken{}, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return ChatGPTToken{}, err
	}
	return tokenFromOAuthResponse(payload, tok.RefreshToken, tok.AccountID)
}

func tokenFromOAuthResponse(payload map[string]any, fallbackRefresh, fallbackAccountID string) (ChatGPTToken, error) {
	access, _ := payload["access_token"].(string)
	if access == "" {
		return ChatGPTToken{}, errors.New("oauth response missing access_token")
	}
	refresh, _ := payload["refresh_token"].(string)
	if refresh == "" {
		refresh = fallbackRefresh
	}
	if refresh == "" {
		return ChatGPTToken{}, errors.New("oauth response missing refresh_token")
	}
	expiresIn := 3600.0
	if v, ok := payload["expires_in"].(float64); ok && v > 0 {
		expiresIn = v
	}
	idToken, _ := payload["id_token"].(string)
	accountID, planType, userID := extractJWTClaims(idToken)
	if accountID == "" {
		accountID = fallbackAccountID
	}
	return ChatGPTToken{
		AccessToken:  access,
		RefreshToken: refresh,
		ExpiresAt:    time.Now().UTC().Add(time.Duration(expiresIn) * time.Second),
		AccountID:    accountID,
		PlanType:     planType,
		UserID:       userID,
	}, nil
}

func extractJWTClaims(idToken string) (accountID, planType, userID string) {
	parts := strings.Split(idToken, ".")
	if len(parts) < 2 {
		return "", "", ""
	}
	dec, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", "", ""
	}
	var claims map[string]any
	if err := json.Unmarshal(dec, &claims); err != nil {
		return "", "", ""
	}
	auth, _ := claims[ChatGPTClaimsNamespace].(map[string]any)
	if auth == nil {
		return "", "", ""
	}
	accountID, _ = auth["chatgpt_account_id"].(string)
	planType, _ = auth["chatgpt_plan_type"].(string)
	userID, _ = auth["chatgpt_user_id"].(string)
	return accountID, planType, userID
}

// RunAuth selects device-code or localhost callback OAuth.
func (s *OAuthTokenStore) RunAuth(ctx context.Context, mode string, onPrompt func(url string, userCode string)) error {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "device":
		return s.RunDeviceAuth(ctx, onPrompt)
	case "local":
		return s.RunLocalCallbackAuth(ctx, onPrompt)
	default:
		if preferDeviceOAuth.Load() {
			return s.RunDeviceAuth(ctx, onPrompt)
		}
		return s.RunLocalCallbackAuth(ctx, onPrompt)
	}
}

// RunDeviceAuth performs headless ChatGPT OAuth Device Code authorization.
func (s *OAuthTokenStore) RunDeviceAuth(ctx context.Context, onPrompt func(verificationURI, userCode string)) error {
	client := &http.Client{Timeout: 30 * time.Second}
	reqBody, _ := json.Marshal(map[string]any{
		"client_id": ChatGPTClientID,
	})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ChatGPTDeviceCodeURL, bytes.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", "https://chatgpt.com")
	req.Header.Set("Referer", "https://chatgpt.com/")

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return fmt.Errorf("device auth failed (%d): %s", resp.StatusCode, string(raw))
	}
	var start map[string]any
	if err := json.Unmarshal(raw, &start); err != nil {
		return err
	}
	deviceAuthID, _ := start["device_auth_id"].(string)
	if deviceAuthID == "" {
		deviceAuthID, _ = start["device_code"].(string)
	}
	userCode, _ := start["user_code"].(string)
	verifyURL, _ := start["verification_uri_complete"].(string)
	if verifyURL == "" {
		verifyURL, _ = start["verification_uri"].(string)
	}
	if verifyURL == "" {
		verifyURL, _ = start["verification_url"].(string)
	}
	if verifyURL == "" {
		verifyURL = "https://auth.openai.com/codex/device"
	}
	if onPrompt != nil {
		onPrompt(verifyURL, userCode)
	}

	interval := 5 * time.Second
	switch iv := start["interval"].(type) {
	case float64:
		if iv > 0 {
			interval = time.Duration(iv) * time.Second
		}
	case string:
		if n, pErr := strconv.Atoi(strings.TrimSpace(iv)); pErr == nil && n > 0 {
			interval = time.Duration(n) * time.Second
		}
	}
	deadline := time.Now().Add(15 * time.Minute)
	var authCode, codeVerifier string
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}

		pollBody, _ := json.Marshal(map[string]any{
			"device_auth_id": deviceAuthID,
			"user_code":      userCode,
		})
		pReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, ChatGPTDeviceTokenURL, bytes.NewReader(pollBody))
		pReq.Header.Set("Content-Type", "application/json")
		pReq.Header.Set("Accept", "application/json")
		pResp, pErr := client.Do(pReq)
		if pErr != nil {
			continue
		}
		pRaw, _ := io.ReadAll(pResp.Body)
		pResp.Body.Close()
		if pResp.StatusCode == http.StatusTooManyRequests {
			interval += 5 * time.Second
			continue
		}
		if pResp.StatusCode == http.StatusForbidden || pResp.StatusCode == http.StatusNotFound {
			continue
		}
		if pResp.StatusCode >= 400 {
			return fmt.Errorf("device auth poll failed (%d): %s", pResp.StatusCode, strings.TrimSpace(string(pRaw)))
		}
		var poll map[string]any
		_ = json.Unmarshal(pRaw, &poll)
		if code, _ := poll["authorization_code"].(string); code != "" {
			authCode = code
			codeVerifier, _ = poll["code_verifier"].(string)
			break
		}
		if e, _ := poll["error"].(string); e == "slow_down" {
			interval += 5 * time.Second
		} else if e != "" && e != "authorization_pending" {
			return fmt.Errorf("oauth error: %s", e)
		}
	}
	if authCode == "" {
		return errors.New("timed out waiting for ChatGPT device authorization")
	}
	if codeVerifier == "" {
		return errors.New("device auth response missing code_verifier")
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", authCode)
	form.Set("redirect_uri", ChatGPTDeviceRedirectURI)
	form.Set("client_id", ChatGPTClientID)
	form.Set("code_verifier", codeVerifier)
	tReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, ChatGPTTokenURL, strings.NewReader(form.Encode()))
	tReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tReq.Header.Set("Accept", "application/json")
	tResp, err := client.Do(tReq)
	if err != nil {
		return err
	}
	defer tResp.Body.Close()
	tRaw, _ := io.ReadAll(tResp.Body)
	if tResp.StatusCode >= 400 {
		return fmt.Errorf("token exchange failed (%d): %s", tResp.StatusCode, string(tRaw))
	}
	var tokPayload map[string]any
	if err := json.Unmarshal(tRaw, &tokPayload); err != nil {
		return err
	}
	tok, err := tokenFromOAuthResponse(tokPayload, "", "")
	if err != nil {
		return err
	}
	return s.SaveToken(tok)
}

// RunLocalCallbackAuth starts a localhost:1455 PKCE callback server if available, falling back to device auth.
func (s *OAuthTokenStore) RunLocalCallbackAuth(ctx context.Context, onPrompt func(url string, userCode string)) error {
	ln, err := net.Listen("tcp", "127.0.0.1:1455")
	if err != nil {
		return s.RunDeviceAuth(ctx, onPrompt)
	}

	stateBytes := make([]byte, 24)
	_, _ = io.ReadFull(rand.Reader, stateBytes)
	state := base64.RawURLEncoding.EncodeToString(stateBytes)

	verifierBytes := make([]byte, 64)
	_, _ = io.ReadFull(rand.Reader, verifierBytes)
	verifier := base64.RawURLEncoding.EncodeToString(verifierBytes)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	redirectURI := "http://localhost:1455/auth/callback"
	q := url.Values{}
	q.Set("client_id", ChatGPTClientID)
	q.Set("response_type", "code")
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", "openid profile email offline_access api.connectors.read api.connectors.invoke")
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	authorizeURL := ChatGPTAuthorizeURL + "?" + q.Encode()

	resCh := make(chan url.Values, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, authorizeURL, http.StatusFound)
	})
	mux.HandleFunc("/auth/callback", func(w http.ResponseWriter, r *http.Request) {
		select {
		case resCh <- r.URL.Query():
		default:
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<!doctype html><html><head><meta name='viewport' content='width=device-width, initial-scale=1'><style>body{margin:0;min-height:100vh;min-height:100dvh;display:grid;place-items:center;text-align:center;padding:1rem;box-sizing:border-box;font-family:system-ui,sans-serif}</style></head><body><h2>ChatGPT sign-in complete. Return to FEDERaiDE.</h2></body></html>"))
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	if onPrompt != nil {
		onPrompt("http://localhost:1455/login", "")
	}

	var query url.Values
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(5 * time.Minute):
		return errors.New("timed out waiting for OAuth callback")
	case query = <-resCh:
	}

	if query.Get("state") != state {
		return errors.New("oauth CSRF state mismatch")
	}
	if errParam := query.Get("error"); errParam != "" {
		return fmt.Errorf("oauth error: %s %s", errParam, query.Get("error_description"))
	}
	code := query.Get("code")
	if code == "" {
		return errors.New("oauth callback missing code")
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	form.Set("client_id", ChatGPTClientID)
	form.Set("code_verifier", verifier)
	tReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, ChatGPTTokenURL, strings.NewReader(form.Encode()))
	tReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tReq.Header.Set("Accept", "application/json")
	tResp, err := (&http.Client{Timeout: 30 * time.Second}).Do(tReq)
	if err != nil {
		return err
	}
	defer tResp.Body.Close()
	tRaw, _ := io.ReadAll(tResp.Body)
	if tResp.StatusCode >= 400 {
		return fmt.Errorf("token exchange failed (%d): %s", tResp.StatusCode, string(tRaw))
	}
	var tokPayload map[string]any
	if err := json.Unmarshal(tRaw, &tokPayload); err != nil {
		return err
	}
	tok, err := tokenFromOAuthResponse(tokPayload, "", "")
	if err != nil {
		return err
	}
	return s.SaveToken(tok)
}

func buildCodexResponsesBody(chatBody map[string]any) ([]byte, error) {
	messages, _ := chatBody["messages"].([]any)
	instructions := "You are a helpful AI assistant."
	var inputMsgs []map[string]any
	assistantIdx := 0

	for _, rawMsg := range messages {
		m, ok := rawMsg.(map[string]any)
		if !ok {
			continue
		}
		role, _ := m["role"].(string)
		content := m["content"]

		switch role {
		case "system":
			if s, ok := content.(string); ok && s != "" {
				instructions = s
			}
		case "user":
			var userContent []map[string]any
			switch c := content.(type) {
			case string:
				if c != "" {
					userContent = append(userContent, map[string]any{"type": "input_text", "text": c})
				}
			case []any:
				for _, blkRaw := range c {
					blk, _ := blkRaw.(map[string]any)
					if blk == nil {
						continue
					}
					switch blk["type"] {
					case "text":
						txt, _ := blk["text"].(string)
						userContent = append(userContent, map[string]any{"type": "input_text", "text": txt})
					case "image_url":
						imgMap, _ := blk["image_url"].(map[string]any)
						u, _ := imgMap["url"].(string)
						userContent = append(userContent, map[string]any{
							"type":      "input_image",
							"detail":    "auto",
							"image_url": u,
						})
					}
				}
			}
			if len(userContent) == 0 {
				userContent = append(userContent, map[string]any{"type": "input_text", "text": " "})
			}
			inputMsgs = append(inputMsgs, map[string]any{"role": "user", "content": userContent})
		case "assistant":
			if s, ok := content.(string); ok && s != "" {
				inputMsgs = append(inputMsgs, map[string]any{
					"type":    "message",
					"role":    "assistant",
					"content": []map[string]any{{"type": "output_text", "text": s, "annotations": []any{}}},
					"status":  "completed",
					"id":      fmt.Sprintf("msg_%d", assistantIdx),
				})
				assistantIdx++
			}
			tcs, _ := m["tool_calls"].([]any)
			for _, tcRaw := range tcs {
				tc, _ := tcRaw.(map[string]any)
				if tc == nil {
					continue
				}
				fn, _ := tc["function"].(map[string]any)
				fnName, _ := fn["name"].(string)
				fnArgs, _ := fn["arguments"].(string)
				if fnArgs == "" {
					fnArgs = "{}"
				}
				callID, _ := tc["id"].(string)
				if callID == "" {
					callID = "call_" + fnName
				}
				inputMsgs = append(inputMsgs, map[string]any{
					"type":      "function_call",
					"call_id":   callID,
					"name":      fnName,
					"arguments": fnArgs,
				})
			}
		case "tool":
			outStr, _ := content.(string)
			if outStr == "" {
				outStr = "(no tool output)"
			}
			callID, _ := m["tool_call_id"].(string)
			inputMsgs = append(inputMsgs, map[string]any{
				"type":    "function_call_output",
				"call_id": callID,
				"output":  outStr,
			})
		}
	}

	if len(inputMsgs) == 0 {
		inputMsgs = []map[string]any{{"role": "user", "content": []map[string]any{{"type": "input_text", "text": "Hello"}}}}
	}
	modelName, _ := chatBody["model"].(string)
	if modelName == "" {
		modelName = "gpt-6-luna"
	}
	respBody := map[string]any{
		"model":        modelName,
		"instructions": instructions,
		"input":        inputMsgs,
		"store":        false,
		"stream":       true,
		"text":         map[string]any{"verbosity": "low"},
		"include":      []string{"reasoning.encrypted_content"},
	}
	if reff, ok := chatBody["reasoning_effort"].(string); ok && reff != "" {
		respBody["reasoning"] = map[string]any{"effort": reff, "summary": "auto"}
	}
	if rawTools, ok := chatBody["tools"].([]any); ok && len(rawTools) > 0 {
		var safeTools []map[string]any
		for _, rt := range rawTools {
			tMap, _ := rt.(map[string]any)
			fn, _ := tMap["function"].(map[string]any)
			safeTools = append(safeTools, map[string]any{
				"type":        "function",
				"name":        fn["name"],
				"description": fn["description"],
				"parameters":  fn["parameters"],
				"strict":      false,
			})
		}
		respBody["tools"] = safeTools
	}
	return json.Marshal(respBody)
}

func translateCodexResponseToChatCompletions(input io.Reader, output io.Writer, modelName string, isStream bool) error {
	var textOut strings.Builder
	toolCalls := map[string]map[string]string{}
	toolOrder := []string{}
	toolIndices := map[string]int{}
	itemToCall := map[string]string{}
	outIdxToCall := map[int]string{}
	nextIdx := 0

	baseChunk := func(delta map[string]any, finish *string) string {
		c := map[string]any{
			"id":      fmt.Sprintf("chatcmpl-%d", time.Now().Unix()),
			"object":  "chat.completion.chunk",
			"created": time.Now().Unix(),
			"model":   modelName,
			"choices": []map[string]any{
				{
					"index":         0,
					"delta":         delta,
					"finish_reason": finish,
				},
			},
		}
		b, _ := json.Marshal(c)
		return "data: " + string(b) + "\n\n"
	}

	registerTC := func(item map[string]any, outIdx *int) (string, int, bool) {
		itemID, _ := item["id"].(string)
		callID, _ := item["call_id"].(string)
		name, _ := item["name"].(string)
		if callID == "" {
			callID = itemID
		}
		if callID == "" {
			callID = fmt.Sprintf("call_%s_%d", name, nextIdx)
		}
		_, exists := toolIndices[callID]
		isNew := !exists
		if isNew {
			toolIndices[callID] = nextIdx
			nextIdx++
			toolOrder = append(toolOrder, callID)
			toolCalls[callID] = map[string]string{"name": name, "arguments": ""}
		}
		if itemID != "" {
			itemToCall[itemID] = callID
		}
		if outIdx != nil {
			outIdxToCall[*outIdx] = callID
		}
		return callID, toolIndices[callID], isNew
	}

	resolveCallID := func(chunk map[string]any) string {
		if cid, _ := chunk["call_id"].(string); cid != "" {
			if _, ok := toolIndices[cid]; ok {
				return cid
			}
		}
		if iid, _ := chunk["item_id"].(string); iid != "" {
			if cid, ok := itemToCall[iid]; ok {
				return cid
			}
		}
		if oi, ok := chunk["output_index"].(float64); ok {
			if cid, ok := outIdxToCall[int(oi)]; ok {
				return cid
			}
		}
		if cid, _ := chunk["call_id"].(string); cid != "" {
			return cid
		}
		iid, _ := chunk["item_id"].(string)
		return iid
	}

	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	completed := false
	for scanner.Scan() {
		line, ok := strings.CutPrefix(strings.TrimSpace(scanner.Text()), "data:")
		if !ok {
			continue
		}
		line = strings.TrimSpace(line)
		if line == "[DONE]" {
			completed = true
			break
		}
		var chunk map[string]any
		if err := json.Unmarshal([]byte(line), &chunk); err != nil {
			continue
		}
		cType, _ := chunk["type"].(string)
		var outDeltas []map[string]any
		switch cType {
		case "response.completed":
			completed = true
		case "error", "response.failed", "response.incomplete":
			return errors.New(i18n.Tf("codex_stream_ended", "Codex stream ended with %s", cType))
		case "response.output_text.delta":
			delta, _ := chunk["delta"].(string)
			if !isStream {
				textOut.WriteString(delta)
			}
			outDeltas = append(outDeltas, map[string]any{"content": delta})
		case "response.output_item.added":
			item, _ := chunk["item"].(map[string]any)
			if item != nil && item["type"] == "function_call" {
				var oiPtr *int
				if oi, ok := chunk["output_index"].(float64); ok {
					v := int(oi)
					oiPtr = &v
				}
				cid, idx, _ := registerTC(item, oiPtr)
				initArgs, _ := item["arguments"].(string)
				if initArgs != "" && toolCalls[cid]["arguments"] == "" {
					toolCalls[cid]["arguments"] = initArgs
				}
				outDeltas = append(outDeltas, map[string]any{
					"tool_calls": []map[string]any{{
						"index":    idx,
						"id":       cid,
						"type":     "function",
						"function": map[string]any{"name": item["name"], "arguments": initArgs},
					}},
				})
			}
		case "response.function_call_arguments.delta":
			cid := resolveCallID(chunk)
			delta, _ := chunk["delta"].(string)
			if tc, ok := toolCalls[cid]; ok {
				tc["arguments"] += delta
			}
			if idx, ok := toolIndices[cid]; ok {
				outDeltas = append(outDeltas, map[string]any{
					"tool_calls": []map[string]any{{
						"index":    idx,
						"function": map[string]any{"arguments": delta},
					}},
				})
			}
		case "response.function_call_arguments.done":
			cid := resolveCallID(chunk)
			fullArgs, _ := chunk["arguments"].(string)
			if tc, ok := toolCalls[cid]; ok && fullArgs != "" && tc["arguments"] == "" {
				tc["arguments"] = fullArgs
				if idx, ok := toolIndices[cid]; ok {
					outDeltas = append(outDeltas, map[string]any{
						"tool_calls": []map[string]any{{
							"index":    idx,
							"function": map[string]any{"arguments": fullArgs},
						}},
					})
				}
			}
		case "response.output_item.done":
			item, _ := chunk["item"].(map[string]any)
			if item != nil && item["type"] == "function_call" {
				var oiPtr *int
				if oi, ok := chunk["output_index"].(float64); ok {
					v := int(oi)
					oiPtr = &v
				}
				cid, idx, isNew := registerTC(item, oiPtr)
				fullArgs, _ := item["arguments"].(string)
				if isNew {
					toolCalls[cid]["arguments"] = fullArgs
					outDeltas = append(outDeltas, map[string]any{
						"tool_calls": []map[string]any{{
							"index":    idx,
							"id":       cid,
							"type":     "function",
							"function": map[string]any{"name": item["name"], "arguments": fullArgs},
						}},
					})
				} else if fullArgs != "" && toolCalls[cid]["arguments"] == "" {
					toolCalls[cid]["arguments"] = fullArgs
					outDeltas = append(outDeltas, map[string]any{
						"tool_calls": []map[string]any{{
							"index":    idx,
							"function": map[string]any{"arguments": fullArgs},
						}},
					})
				}
			}
		}
		if isStream {
			for _, d := range outDeltas {
				if _, err := io.WriteString(output, baseChunk(d, nil)); err != nil {
					return err
				}
			}
		}
		if completed {
			break
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if !completed {
		return io.ErrUnexpectedEOF
	}
	if isStream {
		fin := "stop"
		if len(toolCalls) > 0 {
			fin = "tool_calls"
		}
		_, err := io.WriteString(output, baseChunk(map[string]any{}, &fin)+"data: [DONE]\n\n")
		return err
	}
	var formattedCalls []map[string]any
	for _, cid := range toolOrder {
		tc := toolCalls[cid]
		args := tc["arguments"]
		if args == "" {
			args = "{}"
		}
		formattedCalls = append(formattedCalls, map[string]any{
			"id":   cid,
			"type": "function",
			"function": map[string]any{
				"name":      tc["name"],
				"arguments": args,
			},
		})
	}
	fin := "stop"
	msg := map[string]any{"role": "assistant", "content": textOut.String()}
	if len(formattedCalls) > 0 {
		fin = "tool_calls"
		msg["tool_calls"] = formattedCalls
	}
	resp := map[string]any{
		"id":      fmt.Sprintf("chatcmpl-%d", time.Now().Unix()),
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   modelName,
		"choices": []map[string]any{{
			"index":         0,
			"message":       msg,
			"finish_reason": fin,
		}},
	}
	return json.NewEncoder(output).Encode(resp)
}

func executeCodexRoundTrip(ctx context.Context, client *http.Client, oauthStore *OAuthTokenStore, chatPayload []byte, isStream bool, redact func([]byte) ([]byte, error)) (*http.Response, error) {
	tok, err := oauthStore.GetToken(ctx)
	if err != nil {
		return nil, err
	}
	var chatBody map[string]any
	if err := json.Unmarshal(chatPayload, &chatBody); err != nil {
		return nil, err
	}
	codexBody, err := buildCodexResponsesBody(chatBody)
	if err != nil {
		return nil, err
	}
	codexBody, err = redact(codexBody)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ChatGPTCodexResponsesURL, bytes.NewReader(codexBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	req.Header.Set("originator", "fedlite")
	req.Header.Set("User-Agent", fmt.Sprintf("tau (%s; %s)", runtime.GOOS, runtime.GOARCH))
	req.Header.Set("OpenAI-Beta", "responses=experimental")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	if tok.AccountID != "" {
		req.Header.Set("chatgpt-account-id", tok.AccountID)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return resp, nil
	}
	model, _ := chatBody["model"].(string)
	if model == "" {
		model = "gpt-6-luna"
	}
	h := make(http.Header)
	if !isStream {
		defer resp.Body.Close()
		var body bytes.Buffer
		if err := translateCodexResponseToChatCompletions(resp.Body, &body, model, false); err != nil {
			return nil, err
		}
		h.Set("Content-Type", "application/json")
		return &http.Response{StatusCode: http.StatusOK, Header: h, Body: io.NopCloser(&body)}, nil
	}
	h.Set("Content-Type", "text/event-stream")
	return &http.Response{StatusCode: http.StatusOK, Header: h, Body: codexStream(resp.Body, model)}, nil
}

// Closing the consumer must interrupt both a blocked pipe write and a
// pending network read, even if no more provider events arrive.
type codexBodyReader struct {
	*io.PipeReader
	closeInput func() error
}

func (b codexBodyReader) Close() error { return errors.Join(b.PipeReader.Close(), b.closeInput()) }
func codexStream(input io.ReadCloser, model string) io.ReadCloser {
	r, w := io.Pipe()
	closeInput := sync.OnceValue(input.Close)
	go func() {
		defer worker.Recover(func() { w.CloseWithError(io.ErrUnexpectedEOF) })
		defer closeInput()
		w.CloseWithError(translateCodexResponseToChatCompletions(input, w, model, true))
	}()
	return codexBodyReader{r, closeInput}
}
