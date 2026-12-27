package apis

import (
	"testing"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

func expiryTestRecord(id string) *core.Record {
	record := core.NewRecord(core.NewAuthCollection("expiry_users"))
	record.Id = id
	return record
}

func TestRealtimeClientExpiry(t *testing.T) {
	past, future := time.Now().Add(-time.Minute), time.Now().Add(time.Hour)
	user := expiryTestRecord("user1")

	expired := func(prepare func(client subscriptions.Client)) bool {
		client := subscriptions.NewDefaultClient()
		defer realtimeStopAuthExpiry(client)
		prepare(client)
		result := realtimeExpireClient(client)
		if result && !client.IsDiscarded() {
			t.Error("an expired client must be discarded")
		}
		return result
	}
	// stored without a timer, so that only the check can discard the client
	stored := func(client subscriptions.Client, auth *core.Record) {
		client.Set(realtimeClientAuthExpiryKey, &realtimeAuthExpiry{collectionId: user.Collection().Id, recordId: user.Id, at: past})
		client.Set(RealtimeClientAuthKey, auth)
	}

	cases := []struct {
		name    string
		prepare func(client subscriptions.Client)
		want    bool
	}{
		{"expired", func(c subscriptions.Client) { stored(c, user) }, true},
		{"updated record of the same account", func(c subscriptions.Client) { stored(c, user.Fresh()) }, true},
		{"unset auth keeps the expiry", func(c subscriptions.Client) { stored(c, user); c.Unset(RealtimeClientAuthKey) }, true},
		{"unset auth before the expiry", func(c subscriptions.Client) {
			realtimeBindClientAuth(c, user, future)
			c.Unset(RealtimeClientAuthKey)
		}, false},
		{"unset auth, then subscribed as guest", func(c subscriptions.Client) {
			stored(c, user)
			c.Unset(RealtimeClientAuthKey)
			realtimeBindClientAuth(c, nil, time.Time{})
		}, true},
		{"unset auth, then another account", func(c subscriptions.Client) {
			stored(c, user)
			c.Unset(RealtimeClientAuthKey)
			realtimeBindClientAuth(c, expiryTestRecord("user2"), future)
		}, true},
		{"unset auth, then auth without a known expiry", func(c subscriptions.Client) {
			stored(c, user)
			c.Unset(RealtimeClientAuthKey)
			realtimeBindClientAuth(c, user, time.Time{})
		}, true},
		{"unset auth, then the same account twice", func(c subscriptions.Client) {
			stored(c, user)
			c.Unset(RealtimeClientAuthKey)
			realtimeBindClientAuth(c, user, future)
			realtimeBindClientAuth(c, user, future)
		}, true},
		{"unset auth, then another account twice", func(c subscriptions.Client) {
			stored(c, user)
			c.Unset(RealtimeClientAuthKey)
			realtimeBindClientAuth(c, expiryTestRecord("user2"), future)
			realtimeBindClientAuth(c, expiryTestRecord("user2"), future)
		}, true},
		{"subscribed twice without unset auth", func(c subscriptions.Client) {
			stored(c, user)
			realtimeBindClientAuth(c, user, future)
			realtimeBindClientAuth(c, user, future)
		}, false},
		{"guest that never had auth", func(c subscriptions.Client) {
			realtimeBindClientAuth(c, nil, time.Time{})
			if c.Get(realtimeClientAuthExpiryKey) != nil {
				t.Error("a guest must not have an expiry")
			}
		}, false},
		{"other auth set without a token", func(c subscriptions.Client) { stored(c, expiryTestRecord("user2")) }, false},
		{"auth set without a token", func(c subscriptions.Client) { c.Set(RealtimeClientAuthKey, user) }, false},
		{"not expired", func(c subscriptions.Client) { realtimeBindClientAuth(c, user, future) }, false},
		{"rebound without a known expiry", func(c subscriptions.Client) {
			stored(c, user)
			realtimeBindClientAuth(c, user, time.Time{})
		}, false},
	}
	for _, c := range cases {
		if got := expired(c.prepare); got != c.want {
			t.Errorf("%s: expected %v, got %v", c.name, c.want, got)
		}
	}
}

// Presence, broadcast, replay and the replication source check the delivery.
func TestRealtimeDeliveryIsDeniedToAnExpiredClient(t *testing.T) {
	user := expiryTestRecord("user1")
	client := subscriptions.NewDefaultClient()
	client.Subscribe("topic")
	client.Set(realtimeClientAuthExpiryKey, &realtimeAuthExpiry{collectionId: user.Collection().Id, recordId: user.Id, at: time.Now()})
	client.Set(RealtimeClientAuthKey, user)

	// a nil app proves that the client is refused before any database check
	if realtimeDeliveryAuthorized(nil, client, realtimeSessionStamp(user), "", "topic") || !client.IsDiscarded() {
		t.Error("expected the delivery to be denied and the client discarded")
	}
}

func TestAuthTokenExpiryBelongsToTheTokenRecord(t *testing.T) {
	user := expiryTestRecord("user1")
	at := time.Unix(time.Now().Add(time.Hour).Unix(), 0)

	event := &core.RequestEvent{}
	event.Auth = user
	event.Set(requestEventKeyAuthTokenExpiry, requestTokenExpiry{auth: user, at: at})
	if got := authTokenExpiry(event); !got.Equal(at) {
		t.Errorf("expected %v, got %v", at, got)
	}

	event.Auth = user.Fresh()
	if got := authTokenExpiry(event); !got.IsZero() {
		t.Errorf("a replaced auth must not inherit the expiry, got %v", got)
	}
}
