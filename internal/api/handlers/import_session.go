package handlers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/fjaeckel/ninerlog-api/internal/api/generated"
	"github.com/fjaeckel/ninerlog-api/internal/service/importtemplate"
	"github.com/google/uuid"
)

// In-memory upload session store (token → parsed rows)
type uploadSession struct {
	userID    uuid.UUID
	fileName  string
	format    generated.ImportFormat
	columns   []string
	rows      []map[string]string
	aircraft  []map[string]string             // ForeFlight Aircraft Table rows
	mappings  []generated.ImportColumnMapping // user-confirmed mappings from preview
	createdAt time.Time
	// confirming is set while a confirm request holds the session.
	confirming bool
}

// Bounds on the in-memory upload-session store.
const (
	// maxImportRows caps rows parsed from one file.
	maxImportRows = 20000
	// maxSessionsPerUser caps concurrent pending imports for one user.
	maxSessionsPerUser = 3
	// maxTotalSessions caps pending imports process-wide.
	maxTotalSessions = 100
	// sessionTTL is how long an unconfirmed upload is retained.
	sessionTTL = 15 * time.Minute
)

var (
	uploadSessions = make(map[string]*uploadSession)
	sessionMu      sync.Mutex
)

// errTooManySessions is returned when a user (or the process) already holds the
// maximum number of pending uploads.
var errTooManySessions = fmt.Errorf("too many pending imports")

// storeSession registers a parsed upload, enforcing the per-user and global
// caps. Callers must not hold sessionMu.
func storeSession(token string, sess *uploadSession) error {
	sessionMu.Lock()
	defer sessionMu.Unlock()

	perUser := 0
	for _, s := range uploadSessions {
		if s.userID == sess.userID {
			perUser++
		}
	}
	if perUser >= maxSessionsPerUser || len(uploadSessions) >= maxTotalSessions {
		return errTooManySessions
	}
	uploadSessions[token] = sess
	return nil
}

// liveSession returns userID's unexpired, unclaimed session for token, or nil.
// Callers must hold sessionMu.
func liveSession(token string, userID uuid.UUID) *uploadSession {
	s, ok := uploadSessions[token]
	if !ok || s.userID != userID || s.confirming || time.Since(s.createdAt) > sessionTTL {
		return nil
	}
	return s
}

// lookupSession returns userID's upload session for token, or nil.
func lookupSession(token string, userID uuid.UUID) *uploadSession {
	sessionMu.Lock()
	defer sessionMu.Unlock()
	return liveSession(token, userID)
}

// claimSession marks userID's session for token as confirming and returns a
// snapshot of it, or nil if it is missing, expired or already claimed.
func claimSession(token string, userID uuid.UUID) *uploadSession {
	sessionMu.Lock()
	defer sessionMu.Unlock()
	s := liveSession(token, userID)
	if s == nil {
		return nil
	}
	s.confirming = true
	snapshot := *s
	snapshot.mappings = slices.Clone(s.mappings)
	return &snapshot
}

// releaseSession clears the confirming mark on the session for token, if it
// still exists.
func releaseSession(token string) {
	sessionMu.Lock()
	defer sessionMu.Unlock()
	if s, ok := uploadSessions[token]; ok {
		s.confirming = false
	}
}

// deleteSession removes the upload session for token.
func deleteSession(token string) {
	sessionMu.Lock()
	delete(uploadSessions, token)
	sessionMu.Unlock()
}

func newUploadToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// StartImportSessionReaper evicts expired upload sessions on a timer.
func StartImportSessionReaper(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				cleanupOldSessions()
			}
		}
	}()
}

func cleanupOldSessions() {
	sessionMu.Lock()
	defer sessionMu.Unlock()
	cutoff := time.Now().Add(-sessionTTL)
	for token, s := range uploadSessions {
		if s.createdAt.Before(cutoff) {
			delete(uploadSessions, token)
		}
	}
}

// sessionAuxColumns returns the auxiliary columns of the template the session
// was detected as, or nil for a format with no template.
func sessionAuxColumns(session *uploadSession) map[string]importtemplate.AuxField {
	tpl := importtemplate.ByID(string(session.format))
	if tpl == nil {
		return nil
	}
	return tpl.AuxColumns(session.columns)
}
