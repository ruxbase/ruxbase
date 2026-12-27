package apis

import (
	"sync"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/routine"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
	"golang.org/x/sync/errgroup"
)

// ruxbase: once the server has observed that the session of a realtime client
// was revoked, nothing more is written to it and its connection is closed.

const realtimeClientRevokedKey = "pbRealtimeRevoked"

// realtimeAuthMu makes the comparison of the bound session and its removal
// atomic with the binding of another one.
//
// It is a leaf lock: no hook, query or other lock runs under it except the ones
// of the client itself. The per-client lock isn't used because a subscribe holds
// it while hooks run, and a hook can revoke a session.
var realtimeAuthMu sync.Mutex

// realtimeRevokeClient closes the connection of the client if it is bound to an
// auth record that stale reports as revoked, and reports whether it did.
func realtimeRevokeClient(client subscriptions.Client, stale func(bound *core.Record) bool) bool {
	bound, _ := client.Get(RealtimeClientAuthKey).(*core.Record)
	if bound == nil || !stale(bound) {
		return false
	}

	realtimeAuthMu.Lock()
	defer realtimeAuthMu.Unlock()

	current, _ := client.Get(RealtimeClientAuthKey).(*core.Record)
	if current == nil || realtimeSessionStamp(current) != realtimeSessionStamp(bound) {
		return false // bound again meanwhile
	}

	// the mark is set before the auth state is unset, so that the client is
	// never seen as a guest whose queued messages can be written
	client.Set(realtimeClientRevokedKey, true)
	client.Unset(RealtimeClientAuthKey)
	client.Discard()

	return true
}

// realtimeRevoked reports whether the session of the client was revoked.
func realtimeRevoked(client subscriptions.Client) bool {
	revoked, _ := client.Get(realtimeClientRevokedKey).(bool)
	return revoked
}

// realtimeClosed reports whether nothing more may be written to the client,
// because its session was revoked or its token expired.
func realtimeClosed(client subscriptions.Client) bool {
	return realtimeRevoked(client) || realtimeExpireClient(client)
}

// realtimeRevokeClients revokes the sessions of all clients bound to a matching auth record.
func realtimeRevokeClients(app core.App, stale func(bound *core.Record) bool) error {
	group := new(errgroup.Group)

	for _, chunk := range app.SubscriptionsBroker().ChunkedClients(clientsChunkSize) {
		group.Go(routine.SafeWrap(func() error {
			for _, client := range chunk {
				realtimeRevokeClient(client, stale)
			}
			return nil
		}))
	}

	return group.Wait()
}
