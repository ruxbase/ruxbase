package apis

import (
	"errors"
	"sync"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/security"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// ruxbase: a realtime stream must not outlive the token that authorized it.
//
// The auth token middleware remembers when the token of a request expires, the
// subscribe request stores it with the auth state of the client, and at that time
// the connection is closed. The client reconnects and subscribes with its
// current token. Auth state that wasn't loaded from a token has no known expiry.

const requestEventKeyAuthTokenExpiry = "__pbAuthTokenExpiry"

const realtimeClientAuthExpiryKey = "pbRealtimeAuthExpiry"

var errRealtimeClosed = errors.New("the session of the connection expired or was revoked")

// requestTokenExpiry is bound to the record that the token produced, so that a
// replaced e.Auth doesn't inherit it.
type requestTokenExpiry struct {
	auth *core.Record
	at   time.Time
}

// rememberAuthTokenExpiry stores the expiry of the already verified token.
func rememberAuthTokenExpiry(e *core.RequestEvent, token string, auth *core.Record) {
	// the validation error is ignored: the token was verified a moment ago and
	// its claims are returned also if it expired since then
	claims, _ := security.ParseUnverifiedJWT(token)
	exp, err := claims.GetExpirationTime()
	if err == nil && exp != nil {
		e.Set(requestEventKeyAuthTokenExpiry, requestTokenExpiry{auth: auth, at: exp.Time})
	}
}

// authTokenExpiry returns when the token of the request auth expires, or the
// zero time if it isn't known.
func authTokenExpiry(e *core.RequestEvent) time.Time {
	expiry, ok := e.Get(requestEventKeyAuthTokenExpiry).(requestTokenExpiry)
	if !ok || expiry.auth != e.Auth {
		return time.Time{}
	}
	return expiry.at
}

// realtimeAuthExpiry is the expiry of the auth state of one client, with the
// timer that closes an idle connection.
type realtimeAuthExpiry struct {
	collectionId string
	recordId     string
	at           time.Time

	// limit is the expiry of an earlier, unset auth state of the same client
	// (zero if none). It can't be extended by a later subscribe.
	limit time.Time

	mu      sync.Mutex
	timer   *time.Timer
	stopped bool
}

func (x *realtimeAuthExpiry) arm(client subscriptions.Client) {
	x.mu.Lock()
	defer x.mu.Unlock()

	if x.stopped {
		return
	}
	x.timer = time.AfterFunc(time.Until(x.at), func() {
		// the timer runs on the monotonic clock, the token on the wall clock
		if time.Now().Before(x.at) {
			x.arm(client)
			return
		}
		realtimeExpireClient(client)
	})
}

func (x *realtimeAuthExpiry) stop() {
	x.mu.Lock()
	defer x.mu.Unlock()

	x.stopped = true
	if x.timer != nil {
		x.timer.Stop()
	}
}

// realtimeBindClientAuth sets the auth state of the client and its expiry (zero
// if unknown). The new auth state is never readable without its expiry.
//
// An expiry stays after the auth state is unset, because messages of that
// session can still be queued. A later auth state gets the earlier of both.
//
// It reports whether the client wasn't revoked. It must be called under the
// per-client lock.
func realtimeBindClientAuth(client subscriptions.Client, auth *core.Record, expiresAt time.Time) bool {
	realtimeAuthMu.Lock()
	defer realtimeAuthMu.Unlock()

	if realtimeRevoked(client) {
		return false
	}

	var limit time.Time
	if previous, ok := client.Get(realtimeClientAuthExpiryKey).(*realtimeAuthExpiry); ok {
		limit = previous.limit
		if current, _ := client.Get(RealtimeClientAuthKey).(*core.Record); current == nil {
			if auth == nil {
				return true // the guest keeps the armed expiry
			}
			limit = previous.at
		}
	}
	if !limit.IsZero() && (expiresAt.IsZero() || limit.Before(expiresAt)) {
		expiresAt = limit
	}

	realtimeStopAuthExpiry(client)

	if auth == nil || expiresAt.IsZero() {
		client.Set(RealtimeClientAuthKey, auth)
		client.Unset(realtimeClientAuthExpiryKey)
		return true
	}

	expiry := &realtimeAuthExpiry{collectionId: auth.Collection().Id, recordId: auth.Id, at: expiresAt, limit: limit}
	client.Set(realtimeClientAuthExpiryKey, expiry)
	client.Set(RealtimeClientAuthKey, auth)
	expiry.arm(client)

	// the connection could have been closed while the request was running
	if client.IsDiscarded() {
		expiry.stop()
	}

	return true
}

// realtimeStopAuthExpiry stops the expiry timer of the client, if any.
func realtimeStopAuthExpiry(client subscriptions.Client) {
	if expiry, ok := client.Get(realtimeClientAuthExpiryKey).(*realtimeAuthExpiry); ok {
		expiry.stop()
	}
}

// realtimeExpireClient closes the connection of a client whose token expired and
// reports whether it did. Nothing else may be written to it: the events that
// weren't written are replayed after the reconnect.
func realtimeExpireClient(client subscriptions.Client) bool {
	auth, _ := client.Get(RealtimeClientAuthKey).(*core.Record)

	// read after the auth state, see realtimeBindClientAuth
	expiry, ok := client.Get(realtimeClientAuthExpiryKey).(*realtimeAuthExpiry)
	if !ok || time.Now().Before(expiry.at) {
		return false
	}
	// an unset auth state keeps the expiry, a different one set without a token doesn't
	if auth != nil && (expiry.recordId != auth.Id || expiry.collectionId != auth.Collection().Id) {
		return false
	}

	client.Discard()
	return true
}
