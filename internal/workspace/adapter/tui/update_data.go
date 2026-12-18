package tui

import tea "charm.land/bubbletea/v2"

// One handler per read or result that updateData dispatches and that the
// model takes in place. A handler returning a tea.Cmd may start a follow-up.

// applyBoard takes the board read. A failure is said and leaves the last
// board standing; a fresh board on the sessions screen re-reads the transcript.
func (m *Model) applyBoard(msg boardMsg) tea.Cmd {
	m.loading = false
	m.err = msg.err
	if msg.err != nil {
		return nil
	}
	m.board = msg.board
	m.rebuild()
	if m.screen == screenSessions {
		return m.resyncTranscript()
	}
	return nil
}

// applyAgentsRead takes the agents read. A failure leaves the last sessions
// standing; a fresh read on the sessions screen re-reads the transcript.
func (m *Model) applyAgentsRead(msg agentsMsg) tea.Cmd {
	if msg.err != nil {
		return nil
	}
	m.applyAgents(msg.byRoot)
	m.rebuild()
	if m.screen == screenSessions {
		return m.resyncTranscript()
	}
	return nil
}

// applyBurn takes the burn read.
func (m *Model) applyBurn(msg burnMsg) {
	// A failed read leaves the last burn standing, as the wave's does.
	if msg.err != nil {
		return
	}
	m.burn, m.burnRead = msg.reading, true
	if m.burn.Known {
		m.keepBurn(m.burn.Ratio)
	}
}

// applyWorker takes the worker read; a failure leaves the last one standing.
func (m *Model) applyWorker(msg workerMsg) {
	if msg.err == nil {
		m.worker, m.workerRead = msg.reading, true
	}
}

// applyLibrary takes the saved-task library read.
func (m *Model) applyLibrary(msg libraryMsg) {
	// A failed read leaves the last list standing, as the wave's does.
	m.libraryErr = msg.err
	if msg.err == nil {
		m.library, m.libraryRead = msg.list, true
		m.scrollLibrary(0)
	}
}

// applyOpenSummary takes the open-work summary read.
func (m *Model) applyOpenSummary(msg openSummaryMsg) {
	m.openSummary, m.summaryErr = msg.summary, msg.err
}

// applyLoop takes the work loop's state.
func (m *Model) applyLoop(msg loopMsg) {
	m.loop = msg.state
}

// applySchedules takes the schedules read.
func (m *Model) applySchedules(msg schedulesMsg) {
	// A failed read is said and leaves no stale listing standing, because
	// a schedule drawn from the last read may have been removed since.
	m.schedulesErr = msg.err
	m.schedules, m.schedulesRead = msg.list, msg.err == nil
	m.scrollLibrary(0)
}

// applyDigest takes the digest read.
func (m *Model) applyDigest(msg digestMsg) {
	m.digest, m.digestErr, m.digestRead = msg.record, msg.err, true
}

// applyTranscript takes a transcript read.
func (m *Model) applyTranscript(msg transcriptMsg) {
	// A cursor that moved while the file was being read is not shown the
	// answer to the question it has stopped asking; the board holds it.
	m.heldTranscriptRead(msg)
	if msg.forEntry != m.selectedKey() {
		return
	}
	m.transcriptFor, m.transcript, m.transcriptErr = msg.forEntry, msg.value, msg.err
	m.paneCache = paneLines{forEntry: msg.forEntry, width: msg.width, lines: msg.lines}
}
