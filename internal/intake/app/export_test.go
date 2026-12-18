package app

// Order is the item indices in fetch order, so the rule this package exists
// for is assertable without running anything.
func (p Plan) Order() []int { return append([]int(nil), p.order...) }
