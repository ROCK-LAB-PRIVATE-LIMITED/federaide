package orchestrator

import "sync"

type backgroundChatKey struct{ jobID, senderTeam string }

// backgroundChatQueue orders work within a source. Each caller waits for its
// predecessor or the team context to be canceled before opening a chat.
type backgroundChatQueue struct {
	mu    sync.Mutex
	tails map[backgroundChatKey]chan struct{}
}

func (q *backgroundChatQueue) enqueue(key backgroundChatKey) (<-chan struct{}, func()) {
	q.mu.Lock()
	if q.tails == nil {
		q.tails = make(map[backgroundChatKey]chan struct{})
	}
	previous := q.tails[key]
	done := make(chan struct{})
	q.tails[key] = done
	q.mu.Unlock()
	return previous, func() {
		q.mu.Lock()
		if q.tails[key] == done {
			delete(q.tails, key)
		}
		close(done)
		q.mu.Unlock()
	}
}
