package domain

import "math"

type opKind uint8

const (
	opMatch opKind = iota
	opSub
	opDel
	opIns
)

// op is one step of an alignment. r is the reference word (for an insertion,
// how many reference words precede it) and h the hypothesis word.
type op struct {
	kind opKind
	r, h int
}

// align is the minimum edit alignment of hyp to ref, all three edits costing
// one. It keeps a byte of backtrace per cell: an hour's meeting, about ten
// thousand words a side, is some 100 MB, and no heavier bound was needed.
func align(ref, hyp []word) []op {
	n, m := len(ref), len(hyp)
	back := make([]opKind, (n+1)*(m+1))
	prev, cur := make([]int, m+1), make([]int, m+1)
	for j := 1; j <= m; j++ {
		prev[j] = j
		back[j] = opIns
	}
	for i := 1; i <= n; i++ {
		cur[0] = i
		back[i*(m+1)] = opDel
		for j := 1; j <= m; j++ {
			best, kind := prev[j-1], opMatch
			if ref[i-1].tok != hyp[j-1].tok {
				best, kind = best+1, opSub
			}
			if d := prev[j] + 1; d < best {
				best, kind = d, opDel
			}
			if a := cur[j-1] + 1; a < best {
				best, kind = a, opIns
			}
			cur[j] = best
			back[i*(m+1)+j] = kind
		}
		prev, cur = cur, prev
	}
	var ops []op
	for i, j := n, m; i > 0 || j > 0; {
		kind := back[i*(m+1)+j]
		switch kind {
		case opMatch, opSub:
			i, j = i-1, j-1
			ops = append(ops, op{kind, i, j})
		case opDel:
			i--
			ops = append(ops, op{kind, i, j})
		case opIns:
			j--
			ops = append(ops, op{kind, i, j})
		}
	}
	for a, b := 0, len(ops)-1; a < b; a, b = a+1, b-1 {
		ops[a], ops[b] = ops[b], ops[a]
	}
	return ops
}

// distance is align's edit count without the backtrace, for the speaker
// pairs cpWER weighs before it picks a mapping.
func distance(ref, hyp []word) int {
	m := len(hyp)
	prev, cur := make([]int, m+1), make([]int, m+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ref); i++ {
		cur[0] = i
		for j := 1; j <= m; j++ {
			best := prev[j-1]
			if ref[i-1].tok != hyp[j-1].tok {
				best++
			}
			best = min(best, prev[j]+1, cur[j-1]+1)
			cur[j] = best
		}
		prev, cur = cur, prev
	}
	return prev[m]
}

// assign solves the square assignment problem (Hungarian method, O(n³)):
// the column for each row minimising the summed cost.
func assign(cost [][]int64) []int {
	n := len(cost)
	const inf = math.MaxInt64 / 4
	u, v := make([]int64, n+1), make([]int64, n+1)
	p, way := make([]int, n+1), make([]int, n+1)
	for i := 1; i <= n; i++ {
		p[0] = i
		j0 := 0
		minv := make([]int64, n+1)
		for j := range minv {
			minv[j] = inf
		}
		used := make([]bool, n+1)
		for {
			used[j0] = true
			i0, delta, j1 := p[j0], int64(inf), 0
			for j := 1; j <= n; j++ {
				if used[j] {
					continue
				}
				if c := cost[i0-1][j-1] - u[i0] - v[j]; c < minv[j] {
					minv[j], way[j] = c, j0
				}
				if minv[j] < delta {
					delta, j1 = minv[j], j
				}
			}
			for j := 0; j <= n; j++ {
				if used[j] {
					u[p[j]] += delta
					v[j] -= delta
				} else {
					minv[j] -= delta
				}
			}
			j0 = j1
			if p[j0] == 0 {
				break
			}
		}
		for j0 != 0 {
			j1 := way[j0]
			p[j0] = p[j1]
			j0 = j1
		}
	}
	rows := make([]int, n)
	for j := 1; j <= n; j++ {
		if p[j] > 0 {
			rows[p[j]-1] = j - 1
		}
	}
	return rows
}
