package i18n

import (
	"fmt"
	"sync/atomic"
)

var lookup atomic.Value

func SetLookup(fn func(string) string) {
	lookup.Store(fn)
}

func T(id, fallback string) string {
	if fn, ok := lookup.Load().(func(string) string); ok && fn != nil {
		if s := fn(id); s != "" && s != id {
			return s
		}
	}
	return fallback
}

func Tf(id, fallback string, args ...any) string {
	return fmt.Sprintf(T(id, fallback), args...)
}
