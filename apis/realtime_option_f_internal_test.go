package apis

import "github.com/AbdullahZaher/ruxbase/core"

// BindRealtimeClusterEventsForTest binds wakeCaptured hooks without starting
// the background frontier loop, allowing deterministic read-only verification.
func BindRealtimeClusterEventsForTest(app core.App) {
	bindRealtimeClusterEvents(app)
	if f := realtimeFrontierFor(app); f != nil {
		f.stop()
	}
}

// ObserveCapturedCommitsForTest exposes realtimeObserveCapturedCommits for
// deterministic concurrency and privilege tests.
func ObserveCapturedCommitsForTest(app core.App) (bool, error) {
	return realtimeObserveCapturedCommits(app)
}
