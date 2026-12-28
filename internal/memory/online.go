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

package memory

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/neurosnap/sentences/english"
	"github.com/rock-lab/fedlite/internal/affect"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/llm"
)

var localEmbeddingsDisabled atomic.Bool

func SetLocalEmbeddingsDisabled(v bool) {
	localEmbeddingsDisabled.Store(v)
}

func LocalEmbeddingsDisabled() bool {
	return localEmbeddingsDisabled.Load()
}

type EmbeddingStatus struct {
	ConfiguredProvider string
	ResolvedProvider   string
	Model              string
	Endpoint           string
	KeySource          string
	LocalDisabled      bool
	IndexedRows        int
	DBSignature        string
	Ready              bool
	Disabled           bool
	MissingReason      string
	ActionHint         string
}

func (s EmbeddingStatus) Format() string {
	state := "READY"
	if s.Disabled {
		state = "DISABLED"
	} else if !s.Ready {
		state = "NEEDS SETUP"
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Embedding Status: %s\n", state))
	sb.WriteString(fmt.Sprintf("  Provider (config -> resolved): %s -> %s\n", s.ConfiguredProvider, s.ResolvedProvider))
	sb.WriteString(fmt.Sprintf("  Model                        : %s\n", s.Model))
	sb.WriteString(fmt.Sprintf("  Endpoint                     : %s\n", s.Endpoint))
	sb.WriteString(fmt.Sprintf("  API Key                      : %s\n", s.KeySource))
	if s.DBSignature != "" || s.IndexedRows > 0 {
		sig := s.DBSignature
		if sig == "" {
			sig = "legacy/unrecorded"
		}
		sb.WriteString(fmt.Sprintf("  Episodic DB                  : %d rows (signature: %s)\n", s.IndexedRows, sig))
	}
	if s.MissingReason != "" {
		sb.WriteString(fmt.Sprintf("  Issue                        : %s\n", s.MissingReason))
	}
	if s.ActionHint != "" {
		sb.WriteString(fmt.Sprintf("  Next Step                    : %s", s.ActionHint))
	}
	return strings.TrimRight(sb.String(), "\n")
}

func (e *Engine) resolveEmbeddingConfig(modelOverride string) (provider, model, baseURL, apiKey, keySource, cfgProvider string) {
	gs := config.LoadGlobalSettings()
	model = strings.TrimSpace(modelOverride)
	if model == "" {
		model = strings.TrimSpace(gs.EmbeddingModel)
	}
	if model == "" {
		model = "sentence-transformers/all-MiniLM-L6-v2"
	}
	cfgProvider = strings.ToLower(strings.TrimSpace(gs.EmbeddingProvider))
	if cfgProvider == "" {
		cfgProvider = config.DefaultEmbeddingProvider()
	}
	provider = cfgProvider
	baseURL = strings.TrimRight(strings.TrimSpace(gs.EmbeddingBaseURL), "/")

	if provider == "disabled" {
		return "disabled", model, "disabled (semantic search off)", "", "n/a (embeddings disabled)", cfgProvider
	}

	if provider == "auto" {
		if baseURL != "" {
			if llm.IsGeminiOfficialURL(baseURL) {
				provider = "gemini"
			} else {
				provider = "openai"
			}
		} else {
			ml := strings.ToLower(model)
			switch {
			case strings.HasPrefix(ml, "gemini-") || strings.HasPrefix(ml, "models/gemini-") || ml == "text-embedding-004":
				provider = "gemini"
			case strings.HasPrefix(ml, "text-embedding-") || strings.HasPrefix(ml, "openai/") || strings.HasPrefix(ml, "google/"):
				provider = "openai"
			default:
				provider = "local"
			}
		}
	}

	switch provider {
	case "gemini":
		if baseURL == "" {
			baseURL = "https://generativelanguage.googleapis.com/v1beta"
		} else {
			low := strings.ToLower(baseURL)
			if !strings.Contains(low, "/v1beta") && !strings.Contains(low, "/v1") {
				baseURL += "/v1beta"
			}
		}
	case "openai":
		if baseURL == "" {
			baseURL = "https://api.openai.com/v1"
		}
	case "local":
		baseURL = "local (Cybertron)"
	}

	if provider == "local" {
		keySource = "not needed (local)"
		return provider, model, baseURL, "", keySource, cfgProvider
	}

	if e != nil && e.keystore != nil && !e.keystore.NeedsUnlock() {
		if k := strings.TrimSpace(e.keystore.GetEmbeddingAPIKey()); k != "" {
			apiKey = k
			keySource = "keystore (embedding_api_key)"
		}
	}
	if apiKey == "" {
		if provider == "openai" && llm.IsLocalEndpoint(baseURL) {
			keySource = "optional (local endpoint)"
		} else {
			keySource = "MISSING (checked keystore 'embedding_api_key')"
		}
	}
	return provider, model, baseURL, apiKey, keySource, cfgProvider
}

func (e *Engine) ensureMetaTableLocked() {
	if e.conn == nil {
		return
	}
	_, _ = e.conn.Exec(`CREATE TABLE IF NOT EXISTS embedding_meta (key TEXT PRIMARY KEY, value TEXT);`)
}

func (e *Engine) DiagnosticStatus() EmbeddingStatus {
	prov, model, baseURL, apiKey, keySource, cfgProv := e.resolveEmbeddingConfig("")
	st := EmbeddingStatus{
		ConfiguredProvider: cfgProv,
		ResolvedProvider:   prov,
		Model:              model,
		Endpoint:           baseURL,
		KeySource:          keySource,
		LocalDisabled:      localEmbeddingsDisabled.Load(),
	}

	if e != nil {
		e.dbMu.Lock()
		if e.conn != nil {
			e.ensureMetaTableLocked()
			_ = e.conn.QueryRow(`SELECT COUNT(*) FROM embeddings`).Scan(&st.IndexedRows)
			_ = e.conn.QueryRow(`SELECT value FROM embedding_meta WHERE key = 'active_signature'`).Scan(&st.DBSignature)
		}
		e.dbMu.Unlock()
	}

	switch prov {
	case "disabled":
		st.Ready = false
		st.Disabled = true
		st.MissingReason = "Embeddings are disabled (semantic search off)."
		st.ActionHint = "To enable online embeddings: /settings embedding_provider auto  then  /settings embedding_model gemini-embedding-2  then  /settings embedding_api_key <key>"
		return st
	case "local":
		if st.LocalDisabled {
			st.Ready = false
			st.Disabled = true
			st.MissingReason = "Local offline embeddings (Cybertron) are disabled on iPhone/iSH to stay under iOS RAM limits."
			st.ActionHint = "/settings embedding_provider disabled (keep off), or configure online: /settings embedding_model gemini-embedding-2 + /settings embedding_api_key <key>"
			return st
		}
		st.Ready = true
	case "gemini":
		if apiKey == "" {
			st.Ready = false
			st.MissingReason = fmt.Sprintf("No API key found for Gemini embedding model '%s'.", model)
			st.ActionHint = "/settings embedding_api_key <your-gemini-key>  (or /settings embedding_provider disabled to turn off)"
			return st
		}
		st.Ready = true
	case "openai":
		if apiKey == "" && !llm.IsLocalEndpoint(baseURL) {
			st.Ready = false
			st.MissingReason = fmt.Sprintf("No API key found for OpenAI-compatible embedding model '%s' (%s).", model, baseURL)
			st.ActionHint = "/settings embedding_api_key <your-api-key>  (or /settings embedding_provider disabled to turn off)"
			return st
		}
		st.Ready = true
	default:
		st.Ready = false
		st.Disabled = true
		st.MissingReason = fmt.Sprintf("Unknown embedding_provider '%s'.", prov)
		st.ActionHint = "/settings embedding_provider disabled"
		return st
	}

	curSig := prov + ":" + model
	if st.DBSignature != "" && st.DBSignature != curSig && st.IndexedRows > 0 {
		st.ActionHint = fmt.Sprintf("DB currently holds %s (%d rows); run /reindex_memory to rebuild for %s.", st.DBSignature, st.IndexedRows, curSig)
	}
	return st
}

func (e *Engine) IsDisabled() bool {
	if e == nil {
		return true
	}
	prov, _, _, _, _, _ := e.resolveEmbeddingConfig("")
	return prov == "disabled" || (prov == "local" && localEmbeddingsDisabled.Load())
}

func (e *Engine) CanEmbed() bool {
	if e == nil {
		return false
	}
	return e.DiagnosticStatus().Ready
}

func (e *Engine) ensureSentTok() error {
	e.encodeMu.Lock()
	defer e.encodeMu.Unlock()
	if e.sentTok != nil {
		return nil
	}
	tok, err := english.NewSentenceTokenizer(nil)
	if err != nil {
		return err
	}
	e.sentTok = tok
	return nil
}

func splitOversizedRunes(s string, maxRunes int) []string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return []string{s}
	}
	runes := []rune(s)
	var out []string
	for i := 0; i < len(runes); i += maxRunes {
		end := i + maxRunes
		if end > len(runes) {
			end = len(runes)
		}
		if part := strings.TrimSpace(string(runes[i:end])); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func splitOversizedTexts(texts []string, maxRunes int) []string {
	out := make([]string, 0, len(texts))
	for _, t := range texts {
		out = append(out, splitOversizedRunes(t, maxRunes)...)
	}
	return out
}

type embedHTTPError struct {
	statusCode int
	retryAfter time.Duration
	body       string
}

func (e *embedHTTPError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.statusCode, e.body)
}

func parseRetryAfter(h string) time.Duration {
	h = strings.TrimSpace(h)
	if h == "" {
		return 0
	}
	if secs, err := strconv.Atoi(h); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(h); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

func (e *Engine) doOnlineEmbedChunk(ctx context.Context, chunk []string, prov, model, baseURL, apiKey string) ([][]float64, error) {
	filter, err := e.keystore.ManagedSecretFilter("")
	if err != nil {
		return nil, err
	}
	clean := make([]string, len(chunk))
	for i, text := range chunk {
		clean[i] = filter.Redact(text)
	}
	chunk = clean
	switch prov {
	case "gemini":
		modelID := strings.TrimPrefix(strings.TrimSpace(model), "models/")
		if len(chunk) == 1 {
			endpoint := fmt.Sprintf("%s/models/%s:embedContent", baseURL, modelID)
			body, _ := json.Marshal(map[string]any{
				"model":   "models/" + modelID,
				"content": map[string]any{"parts": []map[string]string{{"text": chunk[0]}}},
			})
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
			if err != nil {
				return nil, err
			}
			req.Header.Set("Content-Type", "application/json")
			if apiKey != "" {
				req.Header.Set("x-goog-api-key", apiKey)
			}
			resp, err := e.httpClient.Do(req)
			if err != nil {
				return nil, err
			}
			raw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode >= 400 {
				return nil, &embedHTTPError{
					statusCode: resp.StatusCode,
					retryAfter: parseRetryAfter(resp.Header.Get("Retry-After")),
					body:       strings.TrimSpace(string(raw)),
				}
			}
			var parsed struct {
				Embedding struct {
					Values []float64 `json:"values"`
				} `json:"embedding"`
			}
			if err := json.Unmarshal(raw, &parsed); err != nil {
				return nil, err
			}
			if len(parsed.Embedding.Values) == 0 {
				return nil, errors.New("Gemini embedContent returned empty vector")
			}
			return [][]float64{parsed.Embedding.Values}, nil
		}

		endpoint := fmt.Sprintf("%s/models/%s:batchEmbedContents", baseURL, modelID)
		reqs := make([]map[string]any, len(chunk))
		for i, t := range chunk {
			reqs[i] = map[string]any{
				"model":   "models/" + modelID,
				"content": map[string]any{"parts": []map[string]string{{"text": t}}},
			}
		}
		body, _ := json.Marshal(map[string]any{"requests": reqs})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if apiKey != "" {
			req.Header.Set("x-goog-api-key", apiKey)
		}
		resp, err := e.httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode >= 400 {
			return nil, &embedHTTPError{
				statusCode: resp.StatusCode,
				retryAfter: parseRetryAfter(resp.Header.Get("Retry-After")),
				body:       strings.TrimSpace(string(raw)),
			}
		}
		var parsed struct {
			Embeddings []struct {
				Values []float64 `json:"values"`
			} `json:"embeddings"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return nil, err
		}
		if len(parsed.Embeddings) != len(chunk) {
			return nil, fmt.Errorf("Gemini batchEmbedContents returned %d vectors for %d texts", len(parsed.Embeddings), len(chunk))
		}
		res := make([][]float64, len(parsed.Embeddings))
		for i, emb := range parsed.Embeddings {
			res[i] = emb.Values
		}
		return res, nil

	case "openai":
		endpoint := baseURL + "/embeddings"
		body, _ := json.Marshal(map[string]any{
			"model": model,
			"input": chunk,
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+apiKey)
		}
		resp, err := e.httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode >= 400 {
			return nil, &embedHTTPError{
				statusCode: resp.StatusCode,
				retryAfter: parseRetryAfter(resp.Header.Get("Retry-After")),
				body:       strings.TrimSpace(string(raw)),
			}
		}
		var parsed struct {
			Data []struct {
				Index     int       `json:"index"`
				Embedding []float64 `json:"embedding"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return nil, err
		}
		if len(parsed.Data) != len(chunk) {
			return nil, fmt.Errorf("embeddings API returned %d vectors for %d texts", len(parsed.Data), len(chunk))
		}
		ordered := make([][]float64, len(chunk))
		for i, d := range parsed.Data {
			idx := d.Index
			if idx < 0 || idx >= len(chunk) {
				idx = i
			}
			ordered[idx] = d.Embedding
		}
		return ordered, nil

	default:
		return nil, fmt.Errorf("unsupported online embedding provider: %s", prov)
	}
}

func (e *Engine) embedBatchOnline(ctx context.Context, texts []string, prov, model, baseURL, apiKey string) ([][]float64, error) {
	return e.embedBatchOnlineWithRetry(ctx, texts, prov, model, baseURL, apiKey, 0, nil)
}

func (e *Engine) embedBatchOnlineWithRetry(
	ctx context.Context,
	texts []string,
	prov, model, baseURL, apiKey string,
	maxRetries int,
	onRetry func(attempt, maxAttempts int, delay time.Duration, reason string),
) ([][]float64, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	if apiKey == "" && !(prov == "openai" && llm.IsLocalEndpoint(baseURL)) {
		return nil, fmt.Errorf("online embedding model '%s' (%s) requires an API key (/settings embedding_api_key <key>)", model, prov)
	}

	const batchSize = 50
	gs := config.LoadGlobalSettings()
	quotaDelay := time.Duration(gs.QuotaRetryDelay * float64(time.Second))
	if quotaDelay <= 0 {
		quotaDelay = 120 * time.Second
	}
	apiDelay := time.Duration(gs.APIRetryDelay * float64(time.Second))
	if apiDelay <= 0 {
		apiDelay = 15 * time.Second
	}

	out := make([][]float64, 0, len(texts))
	for start := 0; start < len(texts); start += batchSize {
		end := start + batchSize
		if end > len(texts) {
			end = len(texts)
		}
		chunk := texts[start:end]

		var vecs [][]float64
		var err error
		for attempt := 0; attempt <= maxRetries; attempt++ {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			vecs, err = e.doOnlineEmbedChunk(ctx, chunk, prov, model, baseURL, apiKey)
			if err == nil {
				break
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}

			var httpErr *embedHTTPError
			isRateLimit := llm.IsRateLimitError(err)
			isFatal := false
			var hdrRetry time.Duration
			if errors.As(err, &httpErr) {
				hdrRetry = httpErr.retryAfter
				if httpErr.statusCode == http.StatusTooManyRequests {
					isRateLimit = true
				} else if httpErr.statusCode >= 400 && httpErr.statusCode < 500 && !isRateLimit {
					isFatal = true
				}
			}
			if isFatal || attempt >= maxRetries {
				return nil, err
			}

			delay := apiDelay
			reason := fmt.Sprintf("Transient error (retry %d/%d)", attempt+1, maxRetries)
			if isRateLimit {
				delay = quotaDelay
				if hdrRetry > delay {
					delay = hdrRetry
				}
				reason = fmt.Sprintf("Rate/TPM limit (retry %d/%d)", attempt+1, maxRetries)
			}
			if onRetry != nil {
				onRetry(attempt+1, maxRetries, delay, reason)
			}
			t := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				t.Stop()
				return nil, ctx.Err()
			case <-t.C:
			}
		}
		out = append(out, vecs...)
	}
	return out, nil
}

func (e *Engine) embedQueryVector(ctx context.Context, query string) ([]float64, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return nil, nil
	}
	prov, model, baseURL, apiKey, _, _ := e.resolveEmbeddingConfig("")
	if prov == "disabled" {
		return nil, errors.New("embeddings are disabled")
	}
	if prov == "local" {
		res, err := e.EmbedText(ctx, trimmed, model)
		if err != nil || len(res) == 0 {
			return nil, err
		}
		return res[0].Vector, nil
	}
	chunks := splitOversizedRunes(trimmed, 8000)
	vecs, err := e.embedBatchOnlineWithRetry(ctx, chunks[:1], prov, model, baseURL, apiKey, 0, nil)
	if err != nil || len(vecs) == 0 {
		return nil, err
	}
	return vecs[0], nil
}

func (e *Engine) embeddingRowStats(expectedDim int) (totalRows int, mismatchRows int) {
	e.dbMu.Lock()
	defer e.dbMu.Unlock()
	if e.conn == nil {
		return 0, 0
	}
	_ = e.conn.QueryRow(`SELECT COUNT(*) FROM embeddings`).Scan(&totalRows)
	if expectedDim > 0 {
		_ = e.conn.QueryRow(`SELECT COUNT(*) FROM embeddings WHERE length(vector) != ?`, expectedDim*8).Scan(&mismatchRows)
	}
	return totalRows, mismatchRows
}

var peerHeader = regexp.MustCompile(`^<AGENT_INTERCOM\s+sender="([^"]+)"[^>]*>`)
var toolHeader = regexp.MustCompile(`^<AGENT_INTERCOM_TOOL_RESPONSE agent="([^"]+)" tool="([^"]+)"`)

// Attribute the entire message before sentence splitting. Only received messages
// carry trusted intercom envelopes. An assistant may quote one in its own reply.
func messageSpeaker(agent, role, text string) string {
	if strings.HasPrefix(text, "### [SYSTEM HISTORICAL RECALL SUMMARY]") || strings.HasPrefix(text, "### [Images preserved from compressed history]") {
		return "Session summary"
	}
	switch role {
	case "ai", "assistant":
		return agent + " (self)"
	case "human", "user":
		if m := peerHeader.FindStringSubmatch(text); m != nil {
			return m[1] + " (teammate)"
		}
		if m := toolHeader.FindStringSubmatch(text); m != nil {
			return "Tool " + m[2] + " via " + m[1]
		}
		return "User"
	}
	return "Unknown"
}

// Older indexes have no speaker. A history index may have been reused after
// compression, so only label sentences still present in the saved message.
func (e HistoryIndexer) backfillSpeaker(agent, sess string, idx int, role, text string) {
	e.dbMu.Lock()
	defer e.dbMu.Unlock()
	if e.conn != nil && e.conn == e.target {
		_, _ = e.conn.Exec(`UPDATE embeddings SET speaker=? WHERE agent_name=? AND session_id=? AND message_idx=? AND speaker IS NULL AND instr(?,text)>0`, messageSpeaker(agent, role, text), agent, sess, idx, text)
	}
}

func (e HistoryIndexer) indexMessageErr(
	ctx context.Context,
	agentName, sessionID string,
	messageIdx int,
	text, modelName, speaker string,
	affectSnapshot *affect.AffectSnapshot,
	maxRetries int,
	onRetry func(attempt, maxAttempts int, delay time.Duration, reason string),
) error {
	if !e.CanEmbed() {
		return nil
	}
	if strings.TrimSpace(text) == "" || strings.HasPrefix(sessionID, "sess_nomem_") {
		return nil
	}

	prov, resolvedModel, baseURL, apiKey, _, _ := e.resolveEmbeddingConfig(modelName)
	var results []sentenceEmbedding
	var err error
	if prov == "local" {
		results, err = e.EmbedText(ctx, text, resolvedModel)
		if err != nil {
			return err
		}
	} else {
		if err := e.ensureSentTok(); err != nil {
			return err
		}
		e.encodeMu.Lock()
		sents := e.sentTok.Tokenize(text)
		e.encodeMu.Unlock()
		var texts []string
		for _, s := range sents {
			if t := strings.TrimSpace(s.Text); t != "" {
				texts = append(texts, t)
			}
		}
		texts = splitOversizedTexts(texts, 8000)
		if len(texts) == 0 {
			return nil
		}
		vecs, embErr := e.embedBatchOnlineWithRetry(ctx, texts, prov, resolvedModel, baseURL, apiKey, maxRetries, onRetry)
		if embErr != nil {
			return embErr
		}
		results = make([]sentenceEmbedding, 0, len(texts))
		for i, t := range texts {
			if i < len(vecs) && len(vecs[i]) > 0 {
				results = append(results, sentenceEmbedding{Text: t, Vector: vecs[i]})
			}
		}
	}
	if len(results) == 0 {
		return nil
	}

	e.dbMu.Lock()
	defer e.dbMu.Unlock()
	if e.conn == nil || e.conn != e.target {
		return nil
	}
	e.ensureMetaTableLocked()
	sig := prov + ":" + resolvedModel
	_, _ = e.conn.Exec(`INSERT OR REPLACE INTO embedding_meta (key, value) VALUES ('active_signature', ?)`, sig)

	tx, err := e.conn.Begin()
	if err != nil {
		return err
	}
	var affJSON sql.NullString
	var salience float64
	if affectSnapshot != nil {
		if b, jErr := json.Marshal(affectSnapshot); jErr == nil {
			affJSON = sql.NullString{String: string(b), Valid: true}
		}
		salience = affectSnapshot.Salience
	}
	// A startup scan and a live delivery can finish concurrently. Match each
	// sentence since compression can reuse an index for a different message.
	stmt, err := tx.Prepare(`INSERT INTO embeddings (agent_name, session_id, message_idx, sentence_idx, text, vector, affect_json, salience, speaker)
 SELECT ?1,?2,?3,?4,?5,?6,?7,?8,?9 WHERE NOT EXISTS (
 SELECT 1 FROM embeddings WHERE agent_name=?1 AND session_id=?2 AND message_idx=?3 AND sentence_idx=?4 AND text=?5 AND speaker=?9)`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()
	for sIdx, res := range results {
		if _, err = stmt.Exec(agentName, sessionID, messageIdx, sIdx, res.Text, float64sToBytes(res.Vector), affJSON, salience, speaker); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func (e *Engine) SearchToolOutput(ctx context.Context, agentName, query, currentSessionID string, queryAffect *affect.AffectSnapshot) string {
	st := e.DiagnosticStatus()
	if st.Disabled {
		return "Semantic search is disabled (embedding_provider = disabled). Use update_core_memory / MEMORY.json."
	}
	if !st.Ready {
		return st.Format()
	}
	matches, err := e.Search(ctx, agentName, query, 5, currentSessionID, queryAffect)
	if err != nil {
		return fmt.Sprintf("Error performing semantic search (%s / %s): %v", st.ResolvedProvider, st.Model, err)
	}
	if len(matches) == 0 {
		qVec, _ := e.embedQueryVector(ctx, query)
		totalRows, mismatchRows := e.embeddingRowStats(len(qVec))
		if totalRows == 0 {
			return fmt.Sprintf("No episodic memories are indexed yet (model: %s). Run /reindex_memory to index past sessions.", st.Model)
		}
		if mismatchRows > 0 {
			return fmt.Sprintf("No matching memories for '%s': %d stored entries use a different embedding dimension than '%s' (%d-d). Run /reindex_memory to rebuild.", query, mismatchRows, st.Model, len(qVec))
		}
		return fmt.Sprintf("No relevant semantic memories found for '%s'.", query)
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Top %d Semantic Memories for %s:\n\n", len(matches), agentName))
	for i, res := range matches {
		pct := int(res.Score * 100)
		feelTag := ""
		if res.AffectLabel != "" {
			feelTag = fmt.Sprintf(" [Feeling: %s]", res.AffectLabel)
		}
		sb.WriteString(fmt.Sprintf("%d. [Speaker: %s] [Relevance: %d%%]%s (Session: %s)\n   \"%s\"\n\n", i+1, res.Speaker, pct, feelTag, res.SessionID, res.Text))
	}
	return sb.String()
}

type rawHistMsg struct {
	Role           string                 `json:"role"`
	Content        string                 `json:"content"`
	AffectSnapshot *affect.AffectSnapshot `json:"affect_snapshot,omitempty"`
	ToolOutputs    []struct {
		Name    string `json:"name"`
		Content string `json:"content"`
	} `json:"tool_outputs"`
}

type ReindexProgress struct {
	Preparing bool
	Done      int
	Total     int
	Embedded  int
	Skipped   int
	WaitSecs  int
	WaitNote  string
}

type ReindexResult struct {
	Embedded int
	Skipped  int
	Total    int
}

func (e *Engine) ReindexAllSessionsProgress(
	ctx context.Context,
	sessionsDir, modelName string,
	forceFresh bool,
	onProgress func(ReindexProgress),
) (ReindexResult, error) {
	st := e.DiagnosticStatus()
	if strings.TrimSpace(modelName) != "" && modelName != st.Model {
		prov, resolvedModel, baseURL, apiKey, _, _ := e.resolveEmbeddingConfig(modelName)
		if prov == "disabled" {
			return ReindexResult{}, errors.New("embeddings are disabled; set /settings embedding_provider gemini (or openai / auto)")
		}
		if prov == "local" && localEmbeddingsDisabled.Load() {
			return ReindexResult{}, errors.New("local offline embeddings are disabled in iPhone/iSH mode; configure an online model such as gemini-embedding-2 via /settings")
		}
		if prov != "local" && apiKey == "" && !(prov == "openai" && llm.IsLocalEndpoint(baseURL)) {
			return ReindexResult{}, fmt.Errorf("online embedding model '%s' (%s) requires an API key (/settings embedding_api_key <key>)", resolvedModel, prov)
		}
		st.ResolvedProvider = prov
		st.Model = resolvedModel
	} else if !st.Ready {
		return ReindexResult{}, errors.New(st.Format())
	}

	entries, err := os.ReadDir(sessionsDir)
	if err != nil {
		return ReindexResult{}, err
	}
	type msgTask struct {
		role   string
		agent  string
		sess   string
		idx    int
		text   string
		affect *affect.AffectSnapshot
	}
	var tasksList []msgTask
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		base := strings.TrimSuffix(name, ".json")
		parts := strings.Split(base, "_")
		if len(parts) < 3 {
			continue
		}
		sessID := parts[0] + "_" + parts[1]
		agentName := strings.Join(parts[2:], "_")
		raw, err := os.ReadFile(filepath.Join(sessionsDir, name))
		if err != nil {
			continue
		}
		var hist []rawHistMsg
		if json.Unmarshal(raw, &hist) != nil {
			continue
		}
		for idx, msg := range hist {
			if msg.Role == "system" || strings.TrimSpace(msg.Content) == "" {
				continue
			}
			tasksList = append(tasksList, msgTask{role: msg.Role, agent: agentName, sess: sessID, idx: idx, text: strings.TrimSpace(msg.Content), affect: msg.AffectSnapshot})
		}
	}

	sort.Slice(tasksList, func(i, j int) bool {
		if tasksList[i].sess != tasksList[j].sess {
			return tasksList[i].sess < tasksList[j].sess
		}
		if tasksList[i].agent != tasksList[j].agent {
			return tasksList[i].agent < tasksList[j].agent
		}
		return tasksList[i].idx < tasksList[j].idx
	})

	sig := st.ResolvedProvider + ":" + st.Model
	type msgKey struct {
		agent string
		sess  string
		idx   int
	}
	missingSpeaker := map[msgKey]bool{}
	indexer := e.HistoryIndexer()

	e.dbMu.Lock()
	var prevSig string
	var rowCount int
	var existingBytes int
	if e.conn != nil {
		e.ensureMetaTableLocked()
		_ = e.conn.QueryRow(`SELECT value FROM embedding_meta WHERE key = 'active_signature'`).Scan(&prevSig)
		_ = e.conn.QueryRow(`SELECT COUNT(*) FROM embeddings`).Scan(&rowCount)
		if rowCount > 0 {
			_ = e.conn.QueryRow(`SELECT length(vector) FROM embeddings LIMIT 1`).Scan(&existingBytes)
		}
	}
	e.dbMu.Unlock()

	needWipe := forceFresh || (prevSig != "" && prevSig != sig)
	if !needWipe && prevSig == "" && rowCount > 0 && existingBytes > 0 && len(tasksList) > 0 {
		if probeVec, pErr := e.embedQueryVector(ctx, "dimension probe"); pErr == nil && len(probeVec) > 0 {
			if len(probeVec)*8 != existingBytes {
				needWipe = true
			}
		}
	}

	e.dbMu.Lock()
	if e.conn != indexer.target {
		e.dbMu.Unlock()
		return ReindexResult{}, errors.New("team changed during indexing")
	}
	if e.conn != nil {
		e.ensureMetaTableLocked()
		if needWipe {
			_, _ = e.conn.Exec(`DELETE FROM embeddings;`)
			_, _ = e.conn.Exec(`VACUUM;`)
		} else {
			if rows, qErr := e.conn.Query(`SELECT agent_name, session_id, message_idx, COUNT(speaker) < COUNT(*) FROM embeddings GROUP BY agent_name, session_id, message_idx`); qErr == nil {
				for rows.Next() {
					var a, s string
					var idx int
					var missing bool
					if rows.Scan(&a, &s, &idx, &missing) == nil {
						missingSpeaker[msgKey{agent: a, sess: s, idx: idx}] = missing
					}
				}
				_ = rows.Close()
			}
		}
		_, _ = e.conn.Exec(`INSERT OR REPLACE INTO embedding_meta (key, value) VALUES ('active_signature', ?)`, sig)
	}
	e.dbMu.Unlock()

	total := len(tasksList)
	if total == 0 {
		return ReindexResult{}, nil
	}

	var pending []msgTask
	skipped := 0
	for _, t := range tasksList {
		if missing, ok := missingSpeaker[msgKey{agent: t.agent, sess: t.sess, idx: t.idx}]; ok {
			if missing {
				indexer.backfillSpeaker(t.agent, t.sess, t.idx, t.role, t.text)
			}
			skipped++
		} else {
			pending = append(pending, t)
		}
	}

	if st.ResolvedProvider == "local" && len(pending) > 0 {
		if onProgress != nil {
			onProgress(ReindexProgress{Preparing: true, Done: skipped, Total: total, Skipped: skipped})
		}
		if _, err := e.getEncoder(ctx, st.Model); err != nil {
			return ReindexResult{Skipped: skipped, Total: total}, err
		}
	}

	embedded := 0
	if onProgress != nil {
		onProgress(ReindexProgress{Done: skipped, Total: total, Embedded: 0, Skipped: skipped})
	}

	for _, t := range pending {
		if ctx.Err() != nil {
			return ReindexResult{Embedded: embedded, Skipped: skipped, Total: total}, ctx.Err()
		}
		err := indexer.indexMessageErr(ctx, t.agent, t.sess, t.idx, t.text, st.Model, messageSpeaker(t.agent, t.role, t.text), t.affect, 5, func(attempt, maxAttempts int, delay time.Duration, reason string) {
			if onProgress != nil {
				secs := int(delay.Seconds() + 0.5)
				if secs < 1 {
					secs = 1
				}
				onProgress(ReindexProgress{
					Done:     skipped + embedded,
					Total:    total,
					Embedded: embedded,
					Skipped:  skipped,
					WaitSecs: secs,
					WaitNote: reason,
				})
			}
		})
		if err != nil {
			return ReindexResult{Embedded: embedded, Skipped: skipped, Total: total}, err
		}
		embedded++
		if onProgress != nil {
			onProgress(ReindexProgress{
				Done:     skipped + embedded,
				Total:    total,
				Embedded: embedded,
				Skipped:  skipped,
			})
		}
	}
	return ReindexResult{Embedded: embedded, Skipped: skipped, Total: total}, nil
}
