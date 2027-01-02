package domain

import (
	"math"
	"slices"
	"sort"
)

// Spearman is the rank correlation between predicted scores and outcomes
// over the ids both hold, with tied values at their average rank, and how
// many ids that was. Undefined (fewer than two ids, or one side constant) is
// NaN, never zero.
func Spearman(pred, outcome map[string]float64) (float64, int) {
	var ids []string
	for id := range pred {
		if _, ok := outcome[id]; ok {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	if len(ids) < 2 {
		return math.NaN(), len(ids)
	}
	x, y := ranks(ids, pred), ranks(ids, outcome)
	return pearson(x, y), len(ids)
}

func ranks(ids []string, v map[string]float64) []float64 {
	order := slices.Clone(ids)
	sort.SliceStable(order, func(i, j int) bool { return v[order[i]] > v[order[j]] })
	rank := map[string]float64{}
	for i := 0; i < len(order); {
		j := i
		for j < len(order) && v[order[j]] == v[order[i]] {
			j++
		}
		avg := float64(i+j+1) / 2 // ranks i+1..j
		for _, id := range order[i:j] {
			rank[id] = avg
		}
		i = j
	}
	out := make([]float64, len(ids))
	for i, id := range ids {
		out[i] = rank[id]
	}
	return out
}

func pearson(x, y []float64) float64 {
	n := float64(len(x))
	var mx, my float64
	for i := range x {
		mx += x[i] / n
		my += y[i] / n
	}
	var sxy, sxx, syy float64
	for i := range x {
		sxy += (x[i] - mx) * (y[i] - my)
		sxx += (x[i] - mx) * (x[i] - mx)
		syy += (y[i] - my) * (y[i] - my)
	}
	if sxx == 0 || syy == 0 {
		return math.NaN()
	}
	return sxy / math.Sqrt(sxx*syy)
}

// TopK is the share of the k ids the grader ranked highest that belong to
// the k best outcomes, over the ids both hold. Outcomes tie (most
// applications are simply rejected), so the best k is ambiguous at its cut:
// an id tied with the k-th best outcome counts, up to as many places as the
// tie leaves open, so a tie can neither flatter nor punish the grader.
func TopK(pred, outcome map[string]float64, k int) float64 {
	var ids []string
	for id := range pred {
		if _, ok := outcome[id]; ok {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	if k <= 0 || len(ids) == 0 {
		return math.NaN()
	}
	k = min(k, len(ids))
	byPred := slices.Clone(ids)
	sort.SliceStable(byPred, func(i, j int) bool { return pred[byPred[i]] > pred[byPred[j]] })
	byOut := slices.Clone(ids)
	sort.SliceStable(byOut, func(i, j int) bool { return outcome[byOut[i]] > outcome[byOut[j]] })
	cut := outcome[byOut[k-1]]
	above := 0 // outcomes strictly better than the cut, all of them in the best k
	for _, id := range byOut {
		if outcome[id] > cut {
			above++
		}
	}
	open := k - above // places the tie at the cut fills
	hits := 0
	for _, id := range byPred[:k] {
		switch {
		case outcome[id] > cut:
			hits++
		case outcome[id] == cut && open > 0:
			hits++
			open--
		}
	}
	return float64(hits) / float64(k)
}
