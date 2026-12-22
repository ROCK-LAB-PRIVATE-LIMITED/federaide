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
	"context"
	"fmt"
	"math/rand"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/rock-lab/fedlite/internal/config"
)

type Pacer struct {
	mu           sync.Mutex
	dynamicDelay float64
	lastCallTime time.Time
}

func NewPacer() *Pacer {
	return &Pacer{}
}

func IsLocalEndpoint(baseURL string) bool {
	if strings.TrimSpace(baseURL) == "" {
		return false
	}
	raw := strings.ToLower(strings.TrimSpace(baseURL))
	toParse := raw
	if !strings.Contains(toParse, "://") {
		toParse = "//" + toParse
	}
	u, err := url.Parse(toParse)
	if err == nil {
		host := u.Hostname()
		if host == "localhost" || strings.HasSuffix(host, ".local") || host == "::1" {
			return true
		}
		if addr, err := netip.ParseAddr(host); err == nil {
			if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() {
				return true
			}
		}
	}
	if strings.Contains(raw, "localhost") || strings.Contains(raw, ".local") || strings.Contains(raw, "::1") {
		return true
	}
	hostPort := strings.Split(strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://"), "/")[0]
	host, _, splitErr := net.SplitHostPort(hostPort)
	if splitErr != nil {
		host = hostPort
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast()
	}
	return false
}

func (p *Pacer) waitSlot(ctx context.Context, baseURL string) error {
	if IsLocalEndpoint(baseURL) {
		return nil
	}
	var sleepNeeded time.Duration
	p.mu.Lock()
	if p.dynamicDelay > 0.0 {
		now := time.Now()
		jitter := (rand.Float64() * 18.0) - 9.0
		target := p.dynamicDelay + jitter
		if target < 10.0 {
			target = 10.0
		}
		targetDur := time.Duration(target * float64(time.Second))
		if p.lastCallTime.IsZero() || now.Sub(p.lastCallTime) > targetDur {
			p.lastCallTime = now.Add(-targetDur)
		}
		elapsed := now.Sub(p.lastCallTime)
		if elapsed < targetDur {
			sleepNeeded = targetDur - elapsed
		}
		p.lastCallTime = now.Add(sleepNeeded)
	}
	p.mu.Unlock()

	if sleepNeeded > 0 {
		t := time.NewTimer(sleepNeeded)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
	return nil
}

func (p *Pacer) RecordSuccess() {
	p.mu.Lock()
	if p.dynamicDelay > 0.0 {
		p.dynamicDelay -= 1.5
		if p.dynamicDelay < 0.0 {
			p.dynamicDelay = 0.0
		}
	}
	p.mu.Unlock()
}

func (p *Pacer) RecordRateLimit() {
	p.mu.Lock()
	if p.dynamicDelay < 56.0 {
		p.dynamicDelay = 65.0
	} else {
		p.dynamicDelay = p.dynamicDelay * 1.5
		if p.dynamicDelay > 120.0 {
			p.dynamicDelay = 120.0
		}
	}
	p.lastCallTime = time.Now()
	p.mu.Unlock()
}

func IsRateLimitError(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	for _, term := range []string{"429", "ratelimit", "rate limit", "exhausted", "quota", "limit exceeded", "too many requests"} {
		if strings.Contains(s, term) {
			return true
		}
	}
	return false
}

func IsFatalAPIError(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "400") || strings.Contains(s, "404") || strings.Contains(s, "not found") || strings.Contains(s, "not exist")
}

// ResilientInvoke mirrors toolbox.resilient_invoke verbatim.
func ResilientInvoke(ctx context.Context, client *Client, pacer *Pacer, req ChatRequest, logFn func(string)) (ChatResponse, error) {
	gs := config.LoadGlobalSettings()
	maxRetries := gs.MaxAPIRetries
	if maxRetries < 1 {
		maxRetries = 20
	}
	retryDelay := time.Duration(gs.APIRetryDelay * float64(time.Second))
	if retryDelay <= 0 {
		retryDelay = 15 * time.Second
	}

	for attempt := 0; attempt < maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return ChatResponse{}, err
		}
		if pacer != nil {
			if err := pacer.waitSlot(ctx, req.BaseURL); err != nil {
				return ChatResponse{}, err
			}
		}

		res, err := client.Invoke(ctx, req)
		if err == nil {
			if pacer != nil {
				pacer.RecordSuccess()
			}
			return res, nil
		}
		if ctx.Err() != nil {
			return ChatResponse{}, ctx.Err()
		}
		if IsRateLimitError(err) {
			if pacer != nil {
				pacer.RecordRateLimit()
			}
			return ChatResponse{}, err
		}
		if IsFatalAPIError(err) {
			if logFn != nil {
				logFn(fmt.Sprintf("FATAL API ERROR: %v", err))
			}
			return ChatResponse{}, err
		}

		firstLine := strings.SplitN(err.Error(), "\n", 2)[0]
		if len(firstLine) > 120 {
			firstLine = firstLine[:120] + "..."
		}
		if logFn != nil {
			logFn(fmt.Sprintf("Connection dropped. Retrying in %ds... (%s)", int(retryDelay.Seconds()), firstLine))
		}
		t := time.NewTimer(retryDelay)
		select {
		case <-ctx.Done():
			t.Stop()
			return ChatResponse{}, ctx.Err()
		case <-t.C:
		}
	}
	return ChatResponse{}, fmt.Errorf("max network retries (%d) exceeded", maxRetries)
}
