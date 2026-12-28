package apis

import (
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/AbdullahZaher/ruxbase/core"
	"github.com/AbdullahZaher/ruxbase/core/cluster"
	"github.com/AbdullahZaher/ruxbase/tools/subscriptions"
)

// RealtimeJournalHorizons exports realtimeJournalHorizons for the tests.
var RealtimeJournalHorizons = realtimeJournalHorizons

// RealtimeWarnStalled exports realtimeWarnStalled for the tests.
var RealtimeWarnStalled = realtimeWarnStalled

// FindOrCreateInstallerSuperuser exports findOrCreateInstallerSuperuser for the tests.
var FindOrCreateInstallerSuperuser = findOrCreateInstallerSuperuser

// RegisterOAuth2AvatarFixtureForTest registers an exact-URL in-memory HTTP response
// for safeFileFromURL during tests without affecting any other URLs or safeHTTPClient.
func RegisterOAuth2AvatarFixtureForTest(rawURL string, contentType string, body string) func() {
	oauth2AvatarFixturesMu.Lock()
	oauth2AvatarFixtures[rawURL] = func() (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{contentType}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	}
	oauth2AvatarFixturesMu.Unlock()

	return func() {
		oauth2AvatarFixturesMu.Lock()
		delete(oauth2AvatarFixtures, rawURL)
		oauth2AvatarFixturesMu.Unlock()
	}
}

// FrontierStats exposes the release loop counters to the local performance diagnostic.
func FrontierStats(app core.App) map[string]int64 {
	if f := realtimeFrontierFor(app); f != nil {
		return f.stats.snapshot()
	}
	return nil
}

// RealtimeCurrentEndPosition exports the newest retained journal position below the
// release horizon (the read that bounds the release loop) for the tests. It runs the
// same statement without starting the release loop.
func RealtimeCurrentEndPosition(app core.App) (RealtimeJournalPosition, error) {
	_, pos, err := (&realtimeFrontier{app: app}).currentEndPosition()
	return pos, err
}

// RealtimeReleaseDeletedRow releases a journal delete row the way an instance
// without prepared messages of it does, for the tests.
func RealtimeReleaseDeletedRow(app core.App, collection *core.Collection, recordId, snapshot string) error {
	event := realtimeReplayStoredEvent{Op: "delete", CollectionId: collection.Id, RecordId: recordId, Snapshot: snapshot}
	event.Id, event.Xid = "rt.test", "1"
	cols := map[string]*core.Collection{collection.Id: collection}
	delivery := (&realtimeFrontier{app: app}).prepare(event, nil, cols, nil, nil, nil, false)
	if delivery.commit == nil {
		return nil
	}
	return realtimeFanOut(app, []realtimeClientDelivery{delivery}, false)
}

// RealtimeHandleClusterRecordMessage delivers a record message of another node, for the tests.
var RealtimeHandleClusterRecordMessage = realtimeHandleClusterRecordMessage

// RealtimeBroadcastReplication delivers replication events the way the replication source does.
func RealtimeBroadcastReplication(app core.App, events ...*cluster.RealtimeEvent) error {
	records, err := realtimeReplicationEventsRecords(app, events)
	if err != nil {
		return err
	}
	for _, event := range events {
		if err := realtimeBroadcastReplicationEvent(app, event, records); err != nil {
			return err
		}
	}
	return nil
}

// RealtimeReleaseStoredRow releases a journal row that carries no captured version, for the tests.
func RealtimeReleaseStoredRow(app core.App, collection *core.Collection, op, recordId string) error {
	event := realtimeReplayStoredEvent{Op: op, CollectionId: collection.Id, RecordId: recordId}
	event.Id, event.Xid = "rt.test", "1"
	cols := map[string]*core.Collection{collection.Id: collection}
	loaded, err := realtimeBatchLoadRecords(app, cols, []realtimeReplayStoredEvent{event})
	if err != nil {
		return err
	}
	delivery := (&realtimeFrontier{app: app}).prepare(event, nil, cols, loaded, nil, nil, false)
	if delivery.commit == nil {
		return nil
	}
	return realtimeFanOut(app, []realtimeClientDelivery{delivery}, false)
}

// RealtimeReleaseCapturedRow releases a journal row carrying the captured version, for the tests.
func RealtimeReleaseCapturedRow(app core.App, collection *core.Collection, op, recordId, snapshot string) error {
	event := realtimeReplayStoredEvent{Op: op, CollectionId: collection.Id, RecordId: recordId, Snapshot: snapshot}
	event.Id, event.Xid = "rt.test", "1"
	cols := map[string]*core.Collection{collection.Id: collection}
	delivery := (&realtimeFrontier{app: app}).prepare(event, nil, cols, nil, nil, nil, false)
	if delivery.commit == nil {
		return nil
	}
	return realtimeFanOut(app, []realtimeClientDelivery{delivery}, false)
}

var RealtimeCheckSnapshotAccess = realtimeCheckRecordSnapshotAccess

var ErrRealtimeSnapshotIncomplete = errRealtimeSnapshotIncomplete

var RealtimeCommittedContentAccessCheck = realtimeCommittedContentAccessCheck

var RealtimeCheckDeletedAccess = realtimeCheckDeletedAccess
var RealtimeDeletedRuleBounds = realtimeDeletedRuleBounds

// RealtimeBuildRecordMessageForTest builds the message of one subscription, for the tests.
var RealtimeBuildRecordMessageForTest = realtimeBuildRecordMessage

// RecordQueueMaxWait exports recordQueueMaxWait for the tests.
var RecordQueueMaxWait = &recordQueueMaxWait

// SetRealtimeWriteTimeoutForTest changes the deadline of one realtime message
// write and returns a function that restores it.
func SetRealtimeWriteTimeoutForTest(timeout time.Duration) func() {
	previous := realtimeWriteTimeout
	realtimeWriteTimeout = timeout
	return func() { realtimeWriteTimeout = previous }
}

// RealtimeExpiryTimerPendingForTest reports whether the auth expiry timer of
// the client is still pending. It stops the timer.
func RealtimeExpiryTimerPendingForTest(client subscriptions.Client) bool {
	expiry, ok := client.Get(realtimeClientAuthExpiryKey).(*realtimeAuthExpiry)
	if !ok {
		return false
	}
	expiry.mu.Lock()
	defer expiry.mu.Unlock()
	return expiry.timer != nil && expiry.timer.Stop()
}

// SetRealtimeCombineDisabled keeps every read of an event on its single statement
// until the returned function is called, to compare both paths.
func SetRealtimeCombineDisabled(disabled bool) func() {
	previous := realtimeCombineDisabled.Swap(disabled)
	return func() { realtimeCombineDisabled.Store(previous) }
}

// RealtimeExpireSessionForTest lets the session of the client's auth state be
// expired, without the timer that would close an idle connection.
func RealtimeExpireSessionForTest(client subscriptions.Client, auth *core.Record) {
	client.Set(realtimeClientAuthExpiryKey, &realtimeAuthExpiry{
		collectionId: auth.Collection().Id,
		recordId:     auth.Id,
		at:           time.Now().Add(-time.Second),
	})
}
