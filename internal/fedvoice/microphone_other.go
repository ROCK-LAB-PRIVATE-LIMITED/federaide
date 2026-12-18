//go:build !windows

package fedvoice

import "context"

func Record(ctx context.Context, device string, emit func([]byte) error) error {
	return recordFFmpeg(ctx, device, emit)
}
