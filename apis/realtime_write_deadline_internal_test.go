package apis

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	deadlines []time.Time
}

func (r *deadlineRecorder) SetWriteDeadline(deadline time.Time) error {
	r.deadlines = append(r.deadlines, deadline)
	return nil
}

func TestRealtimeWriterSharesOneDeadlineAfterDiscard(t *testing.T) {
	response := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	client := subscriptions.NewDefaultClient()
	client.Discard()

	writer := &realtimeWriter{timeout: time.Minute}
	msg := &subscriptions.Message{Name: "test", Data: []byte("{}")}
	for range 2 {
		if err := writer.write(response, client, msg); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// set, clear, set, clear
	if len(response.deadlines) != 4 || response.deadlines[0].IsZero() || !response.deadlines[1].IsZero() {
		t.Fatalf("unexpected deadlines %v", response.deadlines)
	}
	if !response.deadlines[2].Equal(response.deadlines[0]) {
		t.Fatalf("the drain deadline moved from %v to %v", response.deadlines[0], response.deadlines[2])
	}
}
