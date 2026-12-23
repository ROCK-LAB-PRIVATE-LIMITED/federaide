// Package worker isolates panics in background tasks.
package worker

// Recover must be deferred directly by the worker. On panic it runs any
// required cleanup so a failed task cannot leave a turn permanently busy.
func Recover(onPanic func()) {
	if recover() != nil && onPanic != nil {
		onPanic()
	}
}
