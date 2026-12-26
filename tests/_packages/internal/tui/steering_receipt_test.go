package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

func TestSteeringReceiptInTimestampSlot(t *testing.T) {
	receipt := make(chan time.Time, 1)
	u := &UserMsgItem{Author: "User", Text: "wait", receipt: receipt}
	sty := LoadTheme("kitt")
	header := func() string { return strings.Split(ansi.Strip(u.Render(sty, 80, false)), "\n")[0] }
	if isChatItemFinalized(u) || !strings.Contains(header(), brailleFrames[0]) {
		t.Fatal(header())
	}
	u.Advance()
	if !strings.Contains(header(), brailleFrames[1]) {
		t.Fatal(header())
	}
	receipt <- time.Date(2026, 1, 1, 12, 34, 56, 0, time.UTC)
	u.Advance()
	if !isChatItemFinalized(u) || !strings.Contains(header(), "12:34:56") {
		t.Fatal(header())
	}
	ch := make(chan time.Time)
	u.receipt = ch
	close(ch)
	u.Advance()
	if u.IsSpinning() || !u.Timestamp.IsZero() || !strings.Contains(header(), uiText("steering_cancelled")) {
		t.Fatal(header())
	}
}
