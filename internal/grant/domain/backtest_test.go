package domain

import (
	"math"
	"testing"
)

func TestSpearmanPerfectAndReversed(t *testing.T) {
	ids := []string{"a", "b", "c", "d"}
	pred := map[string]float64{"a": 4, "b": 3, "c": 2, "d": 1}
	same := map[string]float64{"a": 40, "b": 30, "c": 20, "d": 10}
	reversed := map[string]float64{"a": 1, "b": 2, "c": 3, "d": 4}
	if got, n := Spearman(pred, same); got != 1 || n != len(ids) {
		t.Fatalf("Spearman(same order) = %v over %d, want 1 over 4", got, n)
	}
	if got, _ := Spearman(pred, reversed); got != -1 {
		t.Fatalf("Spearman(reversed) = %v, want -1", got)
	}
}

// Outcomes of past applications are mostly tied (rejected, rejected, …), so
// ties take their average rank, as Spearman's rho on ranks requires.
func TestSpearmanTiesTakeAverageRank(t *testing.T) {
	pred := map[string]float64{"a": 3, "b": 2, "c": 1}
	outcome := map[string]float64{"a": 1, "b": 0, "c": 0}
	got, _ := Spearman(pred, outcome)
	// ranks pred 1,2,3; outcome 1,2.5,2.5 → Pearson on ranks = 0.866…
	if math.Abs(got-0.8660254) > 1e-6 {
		t.Fatalf("Spearman with ties = %v, want 0.866", got)
	}
}

func TestSpearmanUsesOnlySharedIDs(t *testing.T) {
	pred := map[string]float64{"a": 3, "b": 2, "c": 1, "x": 9}
	outcome := map[string]float64{"a": 3, "b": 2, "c": 1, "y": 0}
	if got, n := Spearman(pred, outcome); got != 1 || n != 3 {
		t.Fatalf("Spearman = %v over %d, want 1 over 3 shared ids", got, n)
	}
}

func TestSpearmanUndefinedIsNaN(t *testing.T) {
	// A constant outcome has no ranking to correlate with: unknown, not zero.
	pred := map[string]float64{"a": 3, "b": 2}
	outcome := map[string]float64{"a": 0, "b": 0}
	if got, _ := Spearman(pred, outcome); !math.IsNaN(got) {
		t.Fatalf("Spearman with constant outcome = %v, want NaN", got)
	}
}

func TestTopKCountsTiesAtTheCut(t *testing.T) {
	pred := map[string]float64{"a": 9, "b": 8, "c": 7, "d": 1}
	// Only d was shortlisted: the grader's top 2 holds none of it.
	outcome := map[string]float64{"a": 0, "b": 0, "c": 0, "d": 1}
	if got := TopK(pred, outcome, 1); got != 0 {
		t.Fatalf("TopK(1) = %v, want 0", got)
	}
	// With k=2 the true top 2 is d plus any of the tied rest, so a and b's
	// tie with the second-best outcome counts one of them.
	if got := TopK(pred, outcome, 2); got != 0.5 {
		t.Fatalf("TopK(2) = %v, want 0.5", got)
	}
	pred["d"] = 10
	if got := TopK(pred, outcome, 1); got != 1 {
		t.Fatalf("TopK(1) after d ranked first = %v, want 1", got)
	}
}
