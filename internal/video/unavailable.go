//go:build 386

package video

import "context"

const Available = false

func Prepare(context.Context, string, string, int, Transcriber) (Result, error) {
	return Result{}, ErrUnavailable
}
