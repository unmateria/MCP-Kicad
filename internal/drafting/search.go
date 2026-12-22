package drafting

import "math/bits"

// queue is a bucket priority queue over small integer costs plus the search
// scratch, one entry per (node, direction of travel).
type queue struct {
	dist    []int32 // cost so far
	key     []int32 // cost so far plus the least that is still to come
	from    []int32 // the state before this one; startState when none
	stamp   []uint32
	run     uint32
	buckets [bucketCount][]int32
	cur     int32
	left    int
}

const (
	bucketCount = 1024 // more than any single step can cost
	startState  = -1
)

func (q *queue) resize(nodes int) {
	q.dist = make([]int32, nodes*4)
	q.key = make([]int32, nodes*4)
	q.from = make([]int32, nodes*4)
	q.stamp = make([]uint32, nodes*4)
	q.run = 0
}

func (q *queue) reset() {
	q.run++
	if q.left > 0 {
		for i := range q.buckets {
			q.buckets[i] = q.buckets[i][:0]
		}
	}
	q.cur, q.left = 0, 0
}

// push offers a cheaper way to reach a state.
func (q *queue) push(state, from, cost, rest int32) {
	if q.stamp[state] == q.run && q.dist[state] <= cost {
		return
	}
	q.cur = min(q.cur, cost+rest) // only the starting states can lower it
	q.stamp[state], q.dist[state], q.from[state], q.key[state] = q.run, cost, from, cost+rest
	i := (cost + rest) % bucketCount
	q.buckets[i] = append(q.buckets[i], state)
	q.left++
}

// pop returns the open state with the least total still possible, or false
// when none is left.
func (q *queue) pop() (state int32, ok bool) {
	for q.left > 0 {
		b := &q.buckets[q.cur%bucketCount]
		if len(*b) == 0 {
			q.cur++
			continue
		}
		s := (*b)[len(*b)-1]
		*b = (*b)[:len(*b)-1]
		q.left--
		if q.key[s] == q.cur { // else a cheaper way was found meanwhile
			q.key[s] = -1
			return s, true
		}
	}
	return 0, false
}

// goals says where a search may end.
type goals struct {
	tips    []int32 // the net's pins not reached yet
	tree    bool    // the net's own wiring, for joining an existing piece
	symbol  bool    // any spot where the net's power symbol fits
	flag    bool    // any spot where a PWR_FLAG fits
	ceiling int32   // give up above this cost
}

// found is where a search ended.
type found struct {
	path   []int32 // nodes from the start to the end
	cost   int32
	symbol Symbol // what stands at the end when hasSymbol
	hasSym bool
}

// rest is the least a wire at node n still has to cost to reach a goal.
func (b *board) rest(n int32, g *goals) int32 {
	switch {
	case g.symbol:
		return 0
	case g.flag, g.tree, len(g.tips) == 0:
		return 0
	}
	x, y := int(n)%b.w, int(n)/b.w
	least := int32(1 << 30)
	for _, t := range g.tips {
		dx, dy := int(t)%b.w-x, int(t)/b.w-y
		least = min(least, int32(max(dx, -dx)+max(dy, -dy)))
	}
	return least * costStep
}

// search finds the cheapest wire from any of the starting nodes to a goal.
func (b *board) search(net int, starts []int32, g goals) (found, bool) {
	q := &b.q
	q.reset()
	q.cur = 1 << 30
	id := int16(net + netShift)
	for _, n := range starts {
		b.start(net, n, &g)
	}

	best := found{cost: g.ceiling + 1}
	bestState := int32(startState)
	for {
		state, ok := q.pop()
		if !ok || q.cur >= best.cost {
			break
		}
		cost := q.dist[state]
		n, d := state>>2, Dir(state&3)

		foreign := b.cross(d)[n]
		if foreign == 0 || foreign == id {
			if extra, sym, hasSym, ok := b.finish(net, n, d, q.from[state] == startState, &g, best.cost-cost); ok && cost+extra < best.cost {
				best.cost, best.symbol, best.hasSym, bestState = cost+extra, sym, hasSym, state
			}
		}
		if b.hn[n] == id || b.vn[n] == id {
			continue // the net's own wiring is an end, never a way through
		}
		for turn := Dir(0); turn < 4; turn++ {
			if turn == d.opposite() || (turn != d && foreign != 0) || b.tipIn[n]&turn.bit() != 0 {
				continue // no way back, straight over a crossing, not into a part
			}
			step, ok := b.step(id, n, turn)
			if !ok {
				continue
			}
			if turn != d {
				step += costBend
			}
			to := b.next(n, turn)
			q.push(to<<2|int32(turn), state, cost+step, b.rest(to, &g))
		}
	}
	if bestState == startState {
		return found{}, false
	}
	// Walk back to the start. The first state's own node is one step past
	// the starting node, which is recovered from its direction.
	for st := bestState; ; st = q.from[st] {
		best.path = append(best.path, st>>2)
		if q.from[st] == startState {
			best.path = append(best.path, b.next(st>>2, Dir(st&3).opposite()))
			break
		}
	}
	for i, j := 0, len(best.path)-1; i < j; i, j = i+1, j-1 {
		best.path[i], best.path[j] = best.path[j], best.path[i]
	}
	return best, true
}

// ownArms is the shape of the net at a node: its wires plus the pin line.
func (b *board) ownArms(id int16, n int32) uint8 {
	var m uint8
	if b.hn[n] == id {
		m |= b.arms[n] & armsH
	}
	if b.vn[n] == id {
		m |= b.arms[n] & armsV
	}
	if b.tip[n] == id {
		m |= b.tipIn[n]
	}
	return m
}

// start opens the search in every direction a new wire can leave node n.
func (b *board) start(net int, n int32, g *goals) {
	id := int16(net + netShift)
	if (b.hn[n] != 0 && b.hn[n] != id) || (b.vn[n] != 0 && b.vn[n] != id) {
		return // a joint on top of a crossing would short the two nets
	}
	own := b.ownArms(id, n)
	for d := Dir(0); d < 4; d++ {
		if own&d.bit() != 0 {
			continue
		}
		cost, ok := b.step(id, n, d)
		if !ok {
			continue
		}
		to := b.next(n, d)
		b.q.push(to<<2|int32(d), startState, cost+b.jointCost(id, n, own, d), b.rest(to, g))
	}
}

// jointCost prices adding a wire in direction d to a node that already has
// the given arms.
func (b *board) jointCost(id int16, n int32, own uint8, d Dir) int32 {
	switch bits.OnesCount8(own) {
	case 0:
		return 0
	case 1:
		if own == d.opposite().bit() {
			return 0
		}
		if b.tip[n] == id && b.skew[n] != 0 {
			return costBend + costSkew
		}
		return costBend
	case 2:
		return costTee
	default:
		return costTee + costFour
	}
}

// step prices moving one cell from n in direction d for a net, and says
// whether that is allowed.
func (b *board) step(id int16, n int32, d Dir) (int32, bool) {
	to := b.next(n, d)
	if to < 0 || b.block[to] || b.boxes[to] != 0 {
		return 0, false
	}
	if t := b.tip[to]; t != noTip && t != id {
		return 0, false
	}
	if b.tipIn[to]&d.opposite().bit() != 0 {
		return 0, false // would come out of the part
	}
	if o := b.axis(d)[to]; o != 0 && o != id {
		return 0, false
	}
	cost := int32(costStep) + int32(b.soft[to])
	if o := b.cross(d)[to]; o != 0 && o != id {
		if !b.runsAcross(to, d) {
			return 0, false
		}
		cost += costCross
	}
	if e := b.escape[to]; e != 0 && e != id {
		cost += costEscape
	}
	if b.crowded(to, d) {
		cost += costTight
	}
	return cost, true
}

// runsAcross reports whether the wire crossing direction d at n goes straight
// through, rather than ending or turning there.
func (b *board) runsAcross(n int32, d Dir) bool {
	straight := uint8(armsH)
	if d.horizontal() {
		straight = armsV
	}
	return b.arms[n]&straight == straight
}

// crowded reports whether a wire runs the same way one cell to either side.
func (b *board) crowded(n int32, d Dir) bool {
	for _, side := range [2]Dir{(d + 1) & 3, (d + 3) & 3} {
		if s := b.next(n, side); s >= 0 && b.axis(d)[s] != 0 {
			return true
		}
	}
	return false
}

// finish says whether a wire arriving at n in direction d may end there and
// what that adds. Anything adding budget or more is of no interest.
func (b *board) finish(net int, n int32, d Dir, short bool, g *goals, budget int32) (extra int32, sym Symbol, hasSym, ok bool) {
	id := int16(net + netShift)
	if b.hn[n] == id || b.vn[n] == id {
		if !g.tree {
			return 0, sym, false, false
		}
		return b.jointCost(id, n, b.ownArms(id, n), d.opposite()), sym, false, true
	}
	if b.tip[n] == id {
		for _, t := range g.tips {
			if t == n {
				return b.jointCost(id, n, b.tipIn[n], d.opposite()), sym, false, true
			}
		}
		return 0, sym, false, false
	}
	if g.symbol && budget > costSymbol {
		if s, cost, ok := b.stand(net, n, d, b.s.Nets[net].Down, b.s.Nets[net].SymbolText); ok {
			if short {
				cost += costStub
			}
			return cost + costSymbol, s, true, true
		}
	}
	if g.flag {
		if s, cost, ok := b.stand(net, n, d, false, 0); ok {
			s.Flag = true
			return cost, s, true, true
		}
	}
	return 0, sym, false, false
}

// stand picks the best way to stand a power symbol at the end of a wire that
// arrives at n travelling in direction d.
func (b *board) stand(net int, n int32, d Dir, down bool, text float64) (Symbol, int32, bool) {
	upright := North
	if down {
		upright = South
	}
	sym := Symbol{Net: net, At: b.point(n)}
	for _, c := range [3]struct {
		points Dir
		cost   int32
	}{{upright, 0}, {d, costSideways}, {upright.opposite(), costUpturned}} {
		if c.points == d.opposite() {
			continue // the wire would run through the symbol
		}
		if sym.Points = c.points; b.fits(sym, text) {
			return sym, c.cost, true
		}
	}
	return sym, 0, false
}

// covers visits the points a power symbol and its name occupy, its connection
// point excluded, until f says stop.
func covers(sym Symbol, text float64, f func(p Point) bool) {
	dir := delta[sym.Points]
	side := Point{dir.Y, dir.X} // perpendicular
	for k := 1; k <= 2; k++ {
		for s := -1; s <= 1; s++ {
			if !f(Point{sym.At.X + dir.X*k + side.X*s, sym.At.Y + dir.Y*k + side.Y*s}) {
				return
			}
		}
	}
	if text == 0 {
		return
	}
	if sym.Points.horizontal() {
		for k := 3; k <= 3+int(text); k++ {
			if !f(Point{sym.At.X + dir.X*k, sym.At.Y}) {
				return
			}
		}
		return
	}
	half := int(text / 2)
	for s := -half; s <= half; s++ {
		if !f(Point{sym.At.X + s, sym.At.Y + dir.Y*3}) {
			return
		}
	}
}

// fits reports whether a power symbol can stand somewhere without covering a
// part, a wire, another symbol or the way out of a pin.
func (b *board) fits(sym Symbol, text float64) bool {
	ok := true
	covers(sym, text, func(p Point) bool {
		n := b.node(p)
		ok = n >= 0 && !b.block[n] && b.tip[n] == noTip && b.boxes[n] == 0 &&
			b.hn[n] == 0 && b.vn[n] == 0 && b.escape[n] == 0
		return ok
	})
	if !ok {
		return false
	}
	// The grid is too coarse for the last half cell of a name.
	for _, r := range outlines(sym, text) {
		for _, o := range b.bodies {
			if r.overlaps(o) {
				return false
			}
		}
		for _, o := range b.marks {
			if r.overlaps(o) {
				return false
			}
		}
	}
	return true
}

// outlines are the boxes a power symbol's drawing and its name fill.
func outlines(sym Symbol, text float64) [2]Rect {
	x, y := float64(sym.At.X), float64(sym.At.Y)
	const gap, name, row = 0.2, 2.2, 1.6 // clearance at the wire, start and height of the name
	switch sym.Points {
	case South:
		return [2]Rect{{x - 1, y + gap, x + 1, y + 2}, {x - text/2, y + name, x + text/2, y + name + row}}
	case North:
		return [2]Rect{{x - 1, y - 2, x + 1, y - gap}, {x - text/2, y - name - row, x + text/2, y - name}}
	case East:
		return [2]Rect{{x + gap, y - 1, x + 2, y + 1}, {x + name, y - row/2, x + name + text, y + row/2}}
	default:
		return [2]Rect{{x - 2, y - 1, x - gap, y + 1}, {x - name - text, y - row/2, x - name, y + row/2}}
	}
}
