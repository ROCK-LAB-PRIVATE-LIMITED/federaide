package llm

import "context"

type activityKey struct{}

// WithActivity reports work outside the normal model turn without creating
// artificial turn boundaries or changing the request deadline.
func WithActivity(ctx context.Context, report func(string)) context.Context {
	return context.WithValue(ctx, activityKey{}, report)
}

func BeginActivity(ctx context.Context, phase string) func() {
	if report, ok := ctx.Value(activityKey{}).(func(string)); ok {
		report(phase)
		return func() { report("") }
	}
	return func() {}
}
