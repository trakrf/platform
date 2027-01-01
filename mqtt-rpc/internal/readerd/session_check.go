package readerd

import "github.com/trakrf/platform/mqtt-rpc/internal/readerrpc"

// checkSession refreshes the session lockout in h.
func (m *Monitor) checkSession(h *readerrpc.Health) {
	if m.deps.Session == nil {
		return
	}
	h.Session, h.SessionHeldBy = "", ""
	if heldBy, locked := m.deps.Session(); locked {
		h.Session, h.SessionHeldBy = readerrpc.SessionLockedOut, heldBy
	}
}
