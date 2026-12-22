package drafting

import (
	"math/bits"
	"sort"
)

// route is how one net is drawn.
type route struct {
	paths   [][]int32 // each from the net's existing wiring to something new
	symbols []Symbol
	pieces  [][]int32 // for a signal net: the pins of each wired piece
	bare    []int32   // for a power net: pins no symbol or wire could reach
}

func (b *board) apply(net int, path []int32) {
	id := int16(net + netShift)
	for i := 1; i < len(path); i++ {
		d := b.dirBetween(path[i-1], path[i])
		for _, e := range [2]struct {
			n int32
			d Dir
		}{{path[i-1], d}, {path[i], d.opposite()}} {
			b.arms[e.n] |= e.d.bit()
			b.axis(e.d)[e.n] = id
		}
	}
}

func (b *board) dirBetween(from, to int32) Dir {
	switch to - from {
	case 1:
		return East
	case -1:
		return West
	case int32(b.w):
		return South
	default:
		return North
	}
}

// lay puts a route on the board; lift takes the net's route off it.
func (b *board) lay(net int, r route) {
	for _, p := range r.paths {
		b.apply(net, p)
	}
	for _, s := range r.symbols {
		b.cover(s, 1)
	}
	b.routes[net] = r
}

func (b *board) lift(net int) route {
	r := b.routes[net]
	id := int16(net + netShift)
	for _, p := range r.paths {
		for _, n := range p {
			if b.hn[n] == id {
				b.hn[n] = 0
				b.arms[n] &^= armsH
			}
			if b.vn[n] == id {
				b.vn[n] = 0
				b.arms[n] &^= armsV
			}
		}
	}
	for _, s := range r.symbols {
		b.cover(s, -1)
	}
	b.routes[net] = route{}
	return r
}

func (b *board) cover(s Symbol, by int16) {
	text := b.s.Nets[s.Net].SymbolText
	if s.Flag {
		text = 0
	}
	covers(s, text, func(p Point) bool {
		if n := b.node(p); n >= 0 {
			b.boxes[n] += by
		}
		return true
	})
	for _, r := range outlines(s, text) {
		if by > 0 {
			b.marks = append(b.marks, r)
			continue
		}
		for i := len(b.marks) - 1; i >= 0; i-- {
			if b.marks[i] == r {
				b.marks = append(b.marks[:i], b.marks[i+1:]...)
				break
			}
		}
	}
}

// variants is how many different ways wire knows to draw a net.
func (b *board) variants(net int) int {
	switch b.s.Nets[net].Kind {
	case Power:
		return 4
	case Signal:
		if n := len(b.netTips[net]); n > 2 {
			return min(n, 6)
		}
		return 1
	}
	return 0
}

// wire draws a net from nothing. The variant picks which pin it starts from,
// which decides where the branches of its tree end up.
func (b *board) wire(net, variant int) {
	switch b.s.Nets[net].Kind {
	case Signal:
		b.wireSignal(net, variant)
	case Power:
		b.wirePower(net, variant)
	}
}

// wireSignal grows a tree from one pin to the nearest one left, over and
// over. A pin that would cost more than a pair of labels starts a new piece.
func (b *board) wireSignal(net, first int) {
	tips := b.netTips[net]
	r := &b.routes[net]
	left := append([]int32(nil), tips...)
	take := func(i int) int32 {
		n := left[i]
		left = append(left[:i], left[i+1:]...)
		return n
	}
	for len(left) > 0 {
		start := take(min(first, len(left)-1))
		first = 0
		piece, reached := []int32{start}, []int32{start}
		for len(left) > 0 {
			f, ok := b.search(net, piece, goals{tips: left, ceiling: costLabels})
			if !ok {
				break
			}
			b.apply(net, f.path)
			r.paths = append(r.paths, f.path)
			piece = append(piece, f.path...)
			for _, n := range f.path {
				for i, t := range left {
					if t == n {
						reached = append(reached, take(i))
						break
					}
				}
			}
		}
		r.pieces = append(r.pieces, reached)
	}
}

// wirePower gives every pin of a supply the nearest of two things: a wire of
// the same supply already drawn, or a spot for a symbol of its own.
func (b *board) wirePower(net, variant int) {
	id := int16(net + netShift)
	tips := append([]int32(nil), b.netTips[net]...)
	key := func(n int32) (int, int) {
		x, y := int(n)%b.w, int(n)/b.w
		switch variant {
		case 0:
			return -y, x
		case 1:
			return y, x
		case 2:
			return x, -y
		}
		return -x, -y
	}
	sort.Slice(tips, func(i, j int) bool {
		a1, a2 := key(tips[i])
		b1, b2 := key(tips[j])
		if a1 != b1 {
			return a1 < b1
		}
		return a2 < b2
	})
	r := &b.routes[net]
	for _, t := range tips {
		if b.hn[t] == id || b.vn[t] == id {
			continue // a wire to another pin already runs over this one
		}
		f, ok := b.search(net, []int32{t}, goals{tree: true, symbol: true, ceiling: costLabels})
		if !ok {
			r.bare = append(r.bare, t)
			continue
		}
		b.apply(net, f.path)
		r.paths = append(r.paths, f.path)
		if f.hasSym {
			r.symbols = append(r.symbols, f.symbol)
			b.cover(f.symbol, 1)
		}
	}
}

// price is what a net's drawing costs as it lies on the board. shared scales
// what two nets do to each other — crossings and tight parallels: 2 when one
// net is judged alone, 1 when summing over every net, so that each is counted
// once.
func (b *board) price(net int, shared int) int {
	id := int16(net + netShift)
	r := &b.routes[net]
	total, common := 0, 0
	b.q.run++ // borrow the search stamps to visit each node once
	for _, p := range r.paths {
		for _, n := range p {
			if b.q.stamp[n] == b.q.run {
				continue
			}
			b.q.stamp[n] = b.q.run
			own := b.ownArms(id, n)
			switch bits.OnesCount8(own) {
			case 2:
				if own != armsH && own != armsV {
					total += costBend
					if b.tip[n] == id && b.skew[n] != 0 {
						total += costSkew
					}
				}
			case 3:
				total += costTee
			case 4:
				total += costTee + costFour
			}
			// Every step is seen from both its ends, hence the halves.
			for d := Dir(0); d < 4; d++ {
				if b.arms[n]&d.bit() == 0 || b.axis(d)[n] != id {
					continue
				}
				total += (costStep + int(b.soft[n])) / 2
				if b.crowded(n, d) {
					common += costTight / 2
				}
			}
			if b.hn[n] != 0 && b.vn[n] != 0 && b.hn[n] != b.vn[n] {
				common += costCross
			}
			if e := b.escape[n]; e != 0 && e != id {
				total += costEscape
			}
		}
	}
	for _, s := range r.symbols {
		if s.Flag {
			continue
		}
		total += costSymbol
		upright := North
		if b.s.Nets[net].Down {
			upright = South
		}
		switch s.Points {
		case upright:
		case upright.opposite():
			total += costUpturned
		default:
			total += costSideways
		}
	}
	if len(r.pieces) > 1 {
		total += costLabels * (len(r.pieces) - 1)
	}
	total += costLabels * len(r.bare)
	return total + common*shared/2
}

// total prices the wiring of the whole sheet.
func (b *board) total() int {
	sum := 0
	for net := range b.routes {
		sum += b.price(net, 1)
	}
	return sum
}

// order lists the nets to draw, the ones with least room to manoeuvre first:
// short before long, supplies after signals because a symbol fits anywhere.
func (b *board) order() []int {
	type entry struct{ net, class, span int }
	var list []entry
	for net := range b.s.Nets {
		tips := b.netTips[net]
		kind := b.s.Nets[net].Kind
		if len(tips) == 0 || kind == Tagged || (kind == Signal && len(tips) < 2) {
			continue
		}
		p := b.point(tips[0])
		lo, hi := p, p
		for _, t := range tips[1:] {
			q := b.point(t)
			lo = Point{min(lo.X, q.X), min(lo.Y, q.Y)}
			hi = Point{max(hi.X, q.X), max(hi.Y, q.Y)}
		}
		e := entry{net: net, span: hi.X - lo.X + hi.Y - lo.Y}
		if kind == Power {
			e.class = 1
		}
		list = append(list, e)
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].class != list[j].class {
			return list[i].class < list[j].class
		}
		return list[i].span < list[j].span
	})
	out := make([]int, len(list))
	for i, e := range list {
		out[i] = e.net
	}
	return out
}

// wireAll draws every net and then goes over them again, up to rounds times,
// redrawing each with all the others in place and keeping what is cheaper.
func (b *board) wireAll(rounds int) {
	order := b.order()
	for _, net := range order {
		b.wire(net, 0)
	}
	for i := 0; i < rounds; i++ {
		better := false
		for _, net := range order {
			if b.redraw(net) {
				better = true
			}
		}
		if !better {
			return
		}
	}
}

// redraw tries every way of drawing a net against the rest of the sheet and
// reports whether one beat what was there.
func (b *board) redraw(net int) bool {
	best := b.price(net, 2)
	kept := b.lift(net)
	better := false
	for v := 0; v < b.variants(net); v++ {
		b.wire(net, v)
		cost := b.price(net, 2)
		r := b.lift(net)
		if cost < best {
			best, kept, better = cost, r, true
		}
	}
	b.lay(net, kept)
	return better
}
