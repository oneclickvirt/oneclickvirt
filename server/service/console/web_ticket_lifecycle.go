package console

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// Web Console tickets are issued by the API package, while instance deletion
// runs in the task service. This small lifecycle registry keeps that boundary
// dependency-free and lets deletion revoke already-issued links immediately.
var webTicketLifecycle = struct {
	sync.RWMutex
	revoked map[uint]time.Time
	streams map[uint]map[context.Context]context.CancelFunc
}{revoked: make(map[uint]time.Time), streams: make(map[uint]map[context.Context]context.CancelFunc)}

const WebTicketTTL = 10 * time.Minute

// Only these upstream operations can use the scoped console session cookie.
func IsViewerInput(method, path string) bool {
	return method == http.MethodPost && (path == "/api/touch" || path == "/api/swipe" || path == "/api/key")
}

// The API ticket itself expires after ten minutes. Keep a revocation marker a
// little longer so a request that was issued immediately before deletion can
// still be rejected, then discard it. This bounds the process-local map even
// when instances are continuously created and deleted.
const webTicketRevocationTTL = 15 * time.Minute

func pruneWebTicketRevocationsLocked(now time.Time) {
	for instanceID, revokedAt := range webTicketLifecycle.revoked {
		if now.Sub(revokedAt) > webTicketRevocationTTL {
			delete(webTicketLifecycle.revoked, instanceID)
		}
	}
}

// BindWebStream rechecks revocation while registering the stream. Re-issuing
// a ticket never clears an older revocation, including during a reset.
func BindWebStream(parent context.Context, id uint, issuedAt, expiresAt time.Time) (context.Context, func(), bool) {
	webTicketLifecycle.Lock()
	defer webTicketLifecycle.Unlock()
	if id == 0 || !time.Now().Before(expiresAt) || !issuedAt.After(webTicketLifecycle.revoked[id]) {
		return nil, nil, false
	}
	ctx, cancel := context.WithDeadline(parent, expiresAt)
	if webTicketLifecycle.streams[id] == nil {
		webTicketLifecycle.streams[id] = make(map[context.Context]context.CancelFunc)
	}
	webTicketLifecycle.streams[id][ctx] = cancel
	return ctx, func() {
		cancel()
		webTicketLifecycle.Lock()
		defer webTicketLifecycle.Unlock()
		delete(webTicketLifecycle.streams[id], ctx)
		if len(webTicketLifecycle.streams[id]) == 0 {
			delete(webTicketLifecycle.streams, id)
		}
	}, true
}

// RevokeWebConsoleTickets invalidates links issued before this call for the
// instance. The API ticket store still applies its own expiry and scope checks.
func RevokeWebConsoleTickets(instanceID uint) {
	if instanceID == 0 {
		return
	}
	webTicketLifecycle.Lock()
	pruneWebTicketRevocationsLocked(time.Now())
	webTicketLifecycle.revoked[instanceID] = time.Now()
	for _, cancel := range webTicketLifecycle.streams[instanceID] {
		cancel()
	}
	delete(webTicketLifecycle.streams, instanceID)
	webTicketLifecycle.Unlock()
}

// WebConsoleTicketsRevoked reports whether a ticket issued at issuedAt is no
// longer valid because its instance entered a deletion/replacement lifecycle.
func WebConsoleTicketsRevoked(instanceID uint, issuedAt time.Time) bool {
	if instanceID == 0 {
		return true
	}
	webTicketLifecycle.Lock()
	pruneWebTicketRevocationsLocked(time.Now())
	revokedAt, ok := webTicketLifecycle.revoked[instanceID]
	webTicketLifecycle.Unlock()
	return ok && !issuedAt.After(revokedAt)
}
