package main

import "fmt"

// rebuildPhase is one of `corpus rebuild`'s passes as its live line
// names it, and what that pass counts.
type rebuildPhase struct {
	label string
	unit  string
}

var rebuildExtractions = rebuildPhase{label: "regenerating extractions", unit: "captures"}

// counting announces phase and returns what its pass reports done of total
// to: both bars, and the live line's count. The announcement is the whole of
// what a log gets, one line per phase, since the spinner's Label reaches a
// terminal only; a pass with nothing to count stays the phase's bare label.
func (p *meetingsProgress) counting(phase rebuildPhase) func(done, total int) {
	p.phase(phase.label)
	return func(done, total int) {
		p.count(done, total)
		if !p.verbose {
			p.spinner.Label(rebuildLabel(phase, done, total))
		}
	}
}

// rebuildLabel is the live line while a phase counts. A function for
// sweepLabel's reason: the spinner reaches a terminal only, so this is where
// what it says is asserted.
func rebuildLabel(phase rebuildPhase, done, total int) string {
	if total <= 0 {
		return phase.label
	}
	return fmt.Sprintf("%s: %d/%d %s", phase.label, done, total, phase.unit)
}
