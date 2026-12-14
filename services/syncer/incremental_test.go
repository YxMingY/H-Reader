package syncer

import (
	"reflect"
	"strings"
	"testing"

	"hreader/services/database"
)

func TestIncrementalPlansRequireBothDirectionalConfirmations(t *testing.T) {
	received := map[string]database.SyncCursor{"origin-a": {Continuous: 12, Tip: "a-12"}}
	ack := map[string]database.SyncCursor{"origin-b": {Continuous: 9, Tip: "b-9"}}
	left := offer(database.Version{Device: "db-a", Epoch: "epoch-a", Sequence: 27}, database.SyncBaseline{
		Common: "confirmed-shared", PeerEpoch: "epoch-b", PeerSeq: 18, Received: received, Acknowledged: ack,
	})
	right := offer(database.Version{Device: "db-b", Epoch: "epoch-b", Sequence: 19}, database.SyncBaseline{
		Common: "confirmed-shared", PeerEpoch: "epoch-a", PeerSeq: 25, Received: ack, Acknowledged: received,
	})
	if !offersMatch(left, right) {
		t.Fatal(left, right)
	}
	for _, change := range []func(*baselineOffer){
		func(o *baselineOffer) { o.Version.Epoch = "epoch-restored" },
		func(o *baselineOffer) { o.Version.Sequence = 17 },
		func(o *baselineOffer) { o.Common = "stale-baseline" },
		func(o *baselineOffer) { o.Received = o.Acknowledged },
	} {
		other := right
		change(&other)
		if offersMatch(left, other) {
			t.Fatal("unsafe offer was accepted", other)
		}
	}
}

func TestIncrementalPlanSelectsGroupsAndExternalConfig(t *testing.T) {
	book := strings.Repeat("a", 40)
	changes := []database.PlannedChange{
		{Change: database.Change{Entity: "notes", Record: book + ":first", Operation: "update"}},
		{Change: database.Change{Entity: "notes", Record: book + ":first", Operation: "delete"}},
		{Change: database.Change{Entity: "chat_messages", Record: "opaque-message-uuid", Operation: "delete"}, Session: "chat:" + book + ":qa"},
		{Change: database.Change{Entity: "chat_rollbacks", Record: "opaque-cut-uuid"}, Session: "chat::library-qa"},
	}
	got, ok := planGroups(changes, true)
	if !ok || !reflect.DeepEqual(got, []string{"book:" + book, "library", "settings"}) {
		t.Fatal(got, ok)
	}
	if got, ok := planGroups(nil, true); !ok || !reflect.DeepEqual(got, []string{"settings"}) {
		t.Fatal("independent config change missed", got, ok)
	}
	changes[2].Session = ""
	if got, ok := planGroups(changes, false); ok || got != nil {
		t.Fatal("unknown deletion scope should force full reconciliation", got)
	}
}
