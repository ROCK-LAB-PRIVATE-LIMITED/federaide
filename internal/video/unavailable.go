//go:build 386

package video

import (
	"context"
	"time"
)

const Available = false

func PrepareWithProgress(context.Context, string, string, int, Transcriber, func(time.Duration)) (Result, error) {
	return Result{}, ErrUnavailable
}
