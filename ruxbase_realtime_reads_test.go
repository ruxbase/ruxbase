package ruxbase

import (
	"testing"

	"github.com/AbdullahZaher/ruxbase/core"
)

// ruxbase: realtime combines the reads of one event for the app that a server
// runs, and not for a type that embeds it, which can replace those reads.
func TestPocketBaseReadsRecordsAsBaseApp(t *testing.T) {
	pb := NewWithConfig(Config{DefaultDataDir: t.TempDir()})

	if !pb.ReadsRecordsAsBaseApp(pb) {
		t.Fatal("expected the standard reads of a PocketBase instance")
	}
	wrapper := struct{ *PocketBase }{pb}
	if wrapper.ReadsRecordsAsBaseApp(wrapper) {
		t.Fatal("a type that embeds PocketBase can replace the reads")
	}
	pb.App = struct{ core.App }{pb.App}
	if pb.ReadsRecordsAsBaseApp(pb) {
		t.Fatal("a wrapped app can replace the reads")
	}
}
