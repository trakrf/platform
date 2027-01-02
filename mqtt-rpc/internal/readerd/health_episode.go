package readerd

// The monitor's side of the EpisodeStore: the unhealthy window and its
// recovery step, carried from one daemon process to the next.

// loadEpisode goes on with the episode an earlier process of this boot left
// open. Nothing is done on it here. The restored window can already be full, so
// unhealthy acts only after outageProbes failed probes in this process.
func (m *Monitor) loadEpisode() {
	if m.deps.Episode == nil {
		return
	}
	badFor, step, ok, err := m.deps.Episode.Load()
	if err != nil {
		m.log.Warn().Err(err).Msg("starting a new unhealthy window")
	}
	if ok {
		m.badSince, m.step = m.deps.Now().Add(-badFor), step
		m.h.Wedged, m.h.Recovery = step != "", step
		m.log.Info().Dur("unhealthy_for", badFor).Str("step", step).Msg("continuing the unhealthy window from before the daemon restart")
	}
}

// saveEpisode records the window and the step for the next daemon process. A
// save that fails costs only that: recovery in this process goes on.
func (m *Monitor) saveEpisode() {
	if m.deps.Episode == nil {
		return
	}
	if err := m.deps.Episode.Save(m.deps.Now().Sub(m.badSince), m.step); err != nil {
		m.log.Error().Err(err).Msg("a daemon restart will start a new unhealthy window")
	}
}

// clearEpisode ends the saved window when the reader answers again.
func (m *Monitor) clearEpisode() {
	if m.deps.Episode == nil {
		return
	}
	if err := m.deps.Episode.Clear(); err != nil {
		m.log.Error().Err(err).Msg("the unhealthy window is over, but its file stays")
	}
}
