package orchestrator

import (
	"slices"
	"testing"
)

// Exercise the scheduler directly so the length of the exchange is independent
// of model latency, session I/O and context compression.
func TestSerialConversationKeepsBoundedAncestry(t *testing.T) {
	turn := func(name string) *stage { return &stage{members: []*assignment{{name: name}}} }
	pending := turn("Final")
	c := coordinator{workflow: &workflow{stages: []*stage{turn("A"), pending}}}
	names := []string{"A", "B", "C"}
	const count = 10000
	for i := range count {
		current := c.stages[c.cursor]
		a := current.members[0]
		if a.name != names[i%3] || !slices.Equal(current.callers, names[:i%3]) {
			t.Fatalf("turn %d: %s %v", i, a.name, current.callers)
		}
		a.children = []*stage{turn(names[(i+1)%3])}
		c.enqueueSerialLocked(a)
		if len(a.children) != 0 || len(c.stages) != i+3 || c.stages[i+2] != pending {
			t.Fatalf("turn %d nested or displaced pending work", i)
		}
		current.joined = true
		c.cursor++
	}
	steps := appendTimeline(nil, c.stages, nil)
	if len(steps) != count+2 || steps[count+1].Members[0].Name != "Final" {
		t.Fatal("lost timeline positions")
	}
}
