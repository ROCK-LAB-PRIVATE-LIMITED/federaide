package contractor

import (
	"encoding/json"
	"time"
)

type UsageLimit struct {
	ResetAt      *time.Time `json:"reset_at,omitempty"`
	NeedsCredits bool       `json:"needs_credits,omitempty"`
}

func (j *Job) setUsageLimit(limit UsageLimit, diagnostic string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.usageLimit = &limit
	j.state = "rate_limited"
	if diagnostic != "" {
		j.diagnostic.WriteString("\n" + diagnostic)
	}
}

func codexUsageLimit(raw json.RawMessage) bool {
	var failure struct {
		CodexErrorInfo string
		Data           json.RawMessage
	}
	if json.Unmarshal(raw, &failure) != nil {
		return false
	}
	if failure.CodexErrorInfo == "usageLimitExceeded" {
		return true
	}
	if len(failure.Data) != 0 {
		var details struct{ CodexErrorInfo string }
		return json.Unmarshal(failure.Data, &details) == nil && details.CodexErrorInfo == "usageLimitExceeded"
	}
	return false
}
