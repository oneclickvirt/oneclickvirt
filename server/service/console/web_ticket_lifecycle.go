package console

import (
	"sync"
	"time"
)

// Web Console tickets are issued by the API package, while instance deletion
// runs in the task service. This small lifecycle registry keeps that boundary
// dependency-free and lets deletion revoke already-issued links immediately.
var webTicketLifecycle = struct {
	sync.RWMutex
	revoked map[uint]time.Time
}{revoked: make(map[uint]time.Time)}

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

// ActivateWebConsoleTickets clears a previous revocation marker before a new
// ticket is issued for a live instance.
func ActivateWebConsoleTickets(instanceID uint) {
	if instanceID == 0 {
		return
	}
	webTicketLifecycle.Lock()
	pruneWebTicketRevocationsLocked(time.Now())
	delete(webTicketLifecycle.revoked, instanceID)
	webTicketLifecycle.Unlock()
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
