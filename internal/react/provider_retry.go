package react

import (
	"context"
	"fmt"
	"time"
)

// ProviderRetry describes one scheduled model request retry.
type ProviderRetry struct {
	Agent, Reason  string
	Attempt, Total int
	Deadline       time.Time
}

type providerRetryHooks interface {
	OnProviderRetry(*ProviderRetry, bool)
}

func waitForProviderRetry(ctx context.Context, hooks Hooks, agent, reason string, attempt, total int, delay time.Duration, log func(string)) error {
	retry := &ProviderRetry{Agent: agent, Reason: reason, Attempt: attempt, Total: total, Deadline: time.Now().Add(delay)}
	current := func() bool { return true }
	if scoped, ok := hooks.(*sessionHooks); ok {
		hooks = scoped.Hooks
		current = scoped.sm.IsCurrent
	}
	if sink, ok := hooks.(providerRetryHooks); ok {
		if current() {
			sink.OnProviderRetry(retry, true)
			defer func() {
				if current() {
					sink.OnProviderRetry(retry, false)
				}
			}()
		}
	} else if log != nil {
		log(fmt.Sprintf("%s. Retrying in %s (attempt %d/%d).", reason, delay, attempt, total))
	}
	timer := time.NewTimer(time.Until(retry.Deadline))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}
