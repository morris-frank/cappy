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
// one. Hirschberg's split keeps memory linear: a backtrace table over a long
// meeting (some 40 thousand words a side) was 1.6 GB; a piece is tabled whole
// only once it is small.
func align(ref, hyp []word) []op {
	var ops []op
	var split func(r0, r1, h0, h1 int)
	split = func(r0, r1, h0, h1 int) {
		if (r1-r0)*(h1-h0) <= 1<<16 || r1-r0 < 2 {
			ops = appendTabled(ops, ref, hyp, r0, r1, h0, h1)
			return
		}
		mid := (r0 + r1) / 2
		fwd := lastRow(ref[r0:mid], hyp[h0:h1], false)
		bwd := lastRow(ref[mid:r1], hyp[h0:h1], true)
		best, at := -1, h0
		for k := 0; k <= h1-h0; k++ {
			if c := fwd[k] + bwd[h1-h0-k]; best < 0 || c < best {
				best, at = c, h0+k
			}
		}
		split(r0, mid, h0, at)
		split(mid, r1, at, h1)
	}
	split(0, len(ref), 0, len(hyp))
	return ops
}

// lastRow is the edit distance of ref to every prefix of hyp, or with
// reversed, of reversed ref to every prefix of reversed hyp.
func lastRow(ref, hyp []word, reversed bool) []int {
	n, m := len(ref), len(hyp)
	at := func(s []word, i int) string {
		if reversed {
			return s[len(s)-1-i].tok
		}
		return s[i].tok
	}
	prev, cur := make([]int, m+1), make([]int, m+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= n; i++ {
		cur[0] = i
		for j := 1; j <= m; j++ {
			best := prev[j-1]
			if at(ref, i-1) != at(hyp, j-1) {
				best++
			}
			cur[j] = min(best, prev[j]+1, cur[j-1]+1)
		}
		prev, cur = cur, prev
	}
	return prev
}

// appendTabled aligns ref[r0:r1] to hyp[h0:h1] with a full backtrace table.
func appendTabled(ops []op, ref, hyp []word, r0, r1, h0, h1 int) []op {
	n, m := r1-r0, h1-h0
	cost := make([]int, (n+1)*(m+1))
	back := make([]opKind, (n+1)*(m+1))
	for j := 1; j <= m; j++ {
		cost[j], back[j] = j, opIns
	}
	for i := 1; i <= n; i++ {
		cost[i*(m+1)], back[i*(m+1)] = i, opDel
		for j := 1; j <= m; j++ {
			best, kind := cost[(i-1)*(m+1)+j-1], opMatch
			if ref[r0+i-1].tok != hyp[h0+j-1].tok {
				best, kind = best+1, opSub
			}
			if d := cost[(i-1)*(m+1)+j] + 1; d < best {
				best, kind = d, opDel
			}
			if a := cost[i*(m+1)+j-1] + 1; a < best {
				best, kind = a, opIns
			}
			cost[i*(m+1)+j], back[i*(m+1)+j] = best, kind
		}
	}
	start := len(ops)
	for i, j := n, m; i > 0 || j > 0; {
		switch kind := back[i*(m+1)+j]; kind {
		case opMatch, opSub:
			i, j = i-1, j-1
			ops = append(ops, op{kind, r0 + i, h0 + j})
		case opDel:
			i--
			ops = append(ops, op{kind, r0 + i, h0 + j})
		case opIns:
			j--
			ops = append(ops, op{kind, r0 + i, h0 + j})
		}
	}
	for a, b := start, len(ops)-1; a < b; a, b = a+1, b-1 {
		ops[a], ops[b] = ops[b], ops[a]
	}
	return ops
}

// distance is align's edit count without the backtrace, for the speaker
// pairs cpWER weighs before it picks a mapping.
func distance(ref, hyp []word) int { return lastRow(ref, hyp, false)[len(hyp)] }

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
