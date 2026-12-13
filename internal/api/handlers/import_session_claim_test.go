package handlers

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/google/uuid"
)

func TestClaimSession_OnlyOneClaimSucceeds(t *testing.T) {
	resetSessions()
	defer resetSessions()

	user := uuid.New()
	if err := storeSession("tok", &uploadSession{userID: user, createdAt: time.Now()}); err != nil {
		t.Fatal(err)
	}

	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if claimSession("tok", user) != nil {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := wins.Load(); got != 1 {
		t.Fatalf("claims = %d, want 1", got)
	}
	if lookupSession("tok", user) != nil {
		t.Error("claimed session still visible to lookupSession")
	}

	releaseSession("tok")
	if claimSession("tok", user) == nil {
		t.Error("released session cannot be claimed again")
	}
}

func TestClaimSession_RejectsOtherUserAndExpired(t *testing.T) {
	resetSessions()
	defer resetSessions()

	user := uuid.New()
	uploadSessions["old"] = &uploadSession{userID: user, createdAt: time.Now().Add(-sessionTTL - time.Second)}
	uploadSessions["live"] = &uploadSession{userID: user, createdAt: time.Now()}

	if claimSession("old", user) != nil || lookupSession("old", user) != nil {
		t.Error("expired session returned")
	}
	if claimSession("live", uuid.New()) != nil {
		t.Error("session claimed by another user")
	}
	if claimSession("missing", user) != nil {
		t.Error("missing session claimed")
	}
}

func TestClaimSession_SnapshotsMappings(t *testing.T) {
	resetSessions()
	defer resetSessions()

	user := uuid.New()
	sess := &uploadSession{
		userID:    user,
		createdAt: time.Now(),
		mappings:  []generated.ImportColumnMapping{{SourceColumn: "A"}},
	}
	uploadSessions["tok"] = sess

	snap := claimSession("tok", user)
	if snap == nil {
		t.Fatal("claim failed")
	}
	sessionMu.Lock()
	sess.mappings[0].SourceColumn = "B"
	sessionMu.Unlock()
	if snap.mappings[0].SourceColumn != "A" {
		t.Errorf("snapshot mapping = %q, want A", snap.mappings[0].SourceColumn)
	}
}

func TestDeleteSession_AfterClaimRemovesIt(t *testing.T) {
	resetSessions()
	defer resetSessions()

	user := uuid.New()
	uploadSessions["tok"] = &uploadSession{userID: user, createdAt: time.Now()}
	if claimSession("tok", user) == nil {
		t.Fatal("claim failed")
	}
	deleteSession("tok")
	releaseSession("tok")
	if claimSession("tok", user) != nil {
		t.Error("deleted session reappeared after release")
	}
}
