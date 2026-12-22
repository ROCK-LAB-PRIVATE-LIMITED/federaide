package orchestrator

import "testing"

func TestBackgroundChatQueueOrdersByJobAndSender(t *testing.T) {
	var queue backgroundChatQueue
	job := backgroundChatKey{jobID: "daily-report"}
	if before, done := queue.enqueue(backgroundChatKey{jobID: "another-job"}); before != nil {
		t.Fatal("unrelated job was blocked")
	} else {
		done()
	}
	before, first := queue.enqueue(job)
	secondWait, second := queue.enqueue(job)
	thirdWait, third := queue.enqueue(job)
	if before != nil || secondWait == nil || thirdWait == nil || secondWait == thirdWait {
		t.Fatal("scheduled runs were not chained in order")
	}
	sender := backgroundChatKey{senderTeam: "daily-report"}
	otherSenderWait, other := queue.enqueue(backgroundChatKey{senderTeam: "other"})
	firstDispatchWait, firstDispatch := queue.enqueue(sender)
	secondDispatchWait, secondDispatch := queue.enqueue(sender)
	if firstDispatchWait != nil || otherSenderWait != nil || secondDispatchWait == nil {
		t.Fatal("dispatches were not scoped to the sending team")
	}
	first()
	<-secondWait
	select {
	case <-thirdWait:
		t.Fatal("third run started before its predecessor finished")
	case <-secondDispatchWait:
		t.Fatal("finishing a scheduled job released an unrelated dispatch")
	default:
	}
	second()
	<-thirdWait
	third()
	firstDispatch()
	<-secondDispatchWait
	secondDispatch()
	other()
	if len(queue.tails) != 0 {
		t.Fatal("completed sources remained in the queue")
	}
}
