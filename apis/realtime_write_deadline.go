package apis

import (
	"errors"
	"net/http"
	"time"

	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// realtimeWriteTimeout is how long one realtime message may take to be written
// and flushed. It applies only while writing, so idle streams aren't limited.
var realtimeWriteTimeout = time.Minute

// realtimeWriter writes the messages of one realtime connection with a deadline,
// so that a subscriber that stops reading can't block its handler forever.
type realtimeWriter struct {
	timeout time.Duration // of one message

	// drainUntil limits the remaining writes of a discarded client all together.
	drainUntil time.Time
}

func (w *realtimeWriter) write(response http.ResponseWriter, client subscriptions.Client, msg *subscriptions.Message) error {
	deadline := time.Now().Add(w.timeout)
	if client.IsDiscarded() {
		if w.drainUntil.IsZero() {
			w.drainUntil = deadline
		}
		deadline = w.drainUntil
	}

	rc := http.NewResponseController(response)
	if err := setRealtimeWriteDeadline(rc, deadline); err != nil {
		return err
	}
	if err := msg.WriteSSE(response, client.Id()); err != nil {
		return err
	}
	if err := rc.Flush(); err != nil {
		return err
	}

	// cleared because HTTP/2 closes also an idle stream when the deadline passes
	return setRealtimeWriteDeadline(rc, time.Time{})
}

func setRealtimeWriteDeadline(rc *http.ResponseController, deadline time.Time) error {
	if err := rc.SetWriteDeadline(deadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}
