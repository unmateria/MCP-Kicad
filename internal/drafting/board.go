package drafting

import "math"

// margin is the blank border, in cells, kept around the parts for wires to go
// round the outside.
const margin = 12

// Values of board.tip besides net+1.
const (
	noTip    = 0
	bareTip  = -1 // a pin on no net: nothing may touch it
	netShift = 1  // net n is stored as n+1 so that zero means empty
)

// board is the sheet as the router sees it: one entry per grid node. A node
// can carry one net's wire horizontally and another's vertically — that is a
// crossing — but never two nets' wires in the same axis.
type board struct {
	s    *Sheet
	x0   int
	y0   int
	w, h int

	// What the parts put there.
	block  []bool  // inside an outline or on a pin line: no wire
	tip    []int16 // the net whose pin tip is here
	tipIn  []uint8 // which directions from a tip lead into its part
	skew   []uint8 // 1 when a sideways exit is ugly at this tip
	soft   []int16 // extra price of passing here
	escape []int16 // net of the pin this node is right in front of

	// What the wiring put there.
	hn, vn []int16 // net running through horizontally / vertically
	arms   []uint8 // directions in which a wire leaves the node
	boxes  []int16 // power symbols and labels covering the node

	routes  []route
	bodies  []Rect    // the parts' outlines and pin numbers
	marks   []Rect    // the power symbols' outlines and names, and the tags
	tags    []Rect    // the names of the nets drawn with labels only
	netTips [][]int32 // per net, the nodes of its pins, in part and pin order

	q queue
}

// node returns the index of a grid point, or -1 outside the board.
func (b *board) node(p Point) int32 {
	x, y := p.X-b.x0, p.Y-b.y0
	if x < 0 || y < 0 || x >= b.w || y >= b.h {
		return -1
	}
	return int32(y*b.w + x)
}

func (b *board) point(n int32) Point {
	return Point{int(n)%b.w + b.x0, int(n)/b.w + b.y0}
}

// next is the node one step away, or -1 at the edge.
func (b *board) next(n int32, d Dir) int32 {
	switch d {
	case East:
		if (int(n)+1)%b.w == 0 {
			return -1
		}
		return n + 1
	case West:
		if int(n)%b.w == 0 {
			return -1
		}
		return n - 1
	case North:
		if int(n) < b.w {
			return -1
		}
		return n - int32(b.w)
	default:
		if int(n) >= b.w*(b.h-1) {
			return -1
		}
		return n + int32(b.w)
	}
}

// axis is the wire layer a direction travels in.
func (b *board) axis(d Dir) []int16 {
	if d.horizontal() {
		return b.hn
	}
	return b.vn
}

func (b *board) cross(d Dir) []int16 {
	if d.horizontal() {
		return b.vn
	}
	return b.hn
}

const (
	armsH = 1<<East | 1<<West
	armsV = 1<<North | 1<<South
)

// resize makes the arrays fit w×h and clears them, reusing their memory.
func (b *board) resize(w, h int) {
	b.w, b.h = w, h
	n := w * h
	if cap(b.block) < n {
		b.block = make([]bool, n)
		b.tip, b.soft, b.escape = make([]int16, n), make([]int16, n), make([]int16, n)
		b.hn, b.vn, b.boxes = make([]int16, n), make([]int16, n), make([]int16, n)
		b.tipIn, b.skew, b.arms = make([]uint8, n), make([]uint8, n), make([]uint8, n)
		b.q.resize(n)
		return
	}
	b.block = b.block[:n]
	clear(b.block)
	for _, a := range []*[]int16{&b.tip, &b.soft, &b.escape, &b.hn, &b.vn, &b.boxes} {
		*a = (*a)[:n]
		clear(*a)
	}
	for _, a := range []*[]uint8{&b.tipIn, &b.skew, &b.arms} {
		*a = (*a)[:n]
		clear(*a)
	}
}

// load lays the parts out on an empty board.
func (b *board) load(s *Sheet) {
	b.s = s
	ext := extent(s.Parts)
	b.x0, b.y0 = int(math.Floor(ext.X1))-margin, int(math.Floor(ext.Y1))-margin
	b.resize(int(math.Ceil(ext.X2))+margin-b.x0+1, int(math.Ceil(ext.Y2))+margin-b.y0+1)

	if cap(b.netTips) < len(s.Nets) {
		b.netTips = make([][]int32, len(s.Nets))
		b.routes = make([]route, len(s.Nets))
	}
	b.netTips, b.routes = b.netTips[:len(s.Nets)], b.routes[:len(s.Nets)]
	for i := range b.netTips {
		b.netTips[i] = b.netTips[i][:0]
		b.routes[i] = route{}
	}

	b.bodies, b.marks = b.bodies[:0], b.marks[:0]
	for i := range s.Parts {
		p := &s.Parts[i]
		b.bodies = append(b.bodies, p.pose().Body.shift(p.Pos))
		if p.Numbered {
			for _, pin := range p.pose().Pins {
				b.bodies = append(b.bodies, numberBox(pin).shift(p.Pos))
			}
		}
	}
	for y := b.y0; y < b.y0+b.h; y++ {
		for x := b.x0; x < b.x0+b.w; x++ {
			if x&1 != 0 || y&1 != 0 {
				b.soft[b.node(Point{x, y})] = costOdd
			}
		}
	}
	for i := range s.Parts {
		b.loadBody(&s.Parts[i])
	}
	for i := range s.Parts {
		b.loadPins(&s.Parts[i])
	}
	for i := range s.Parts {
		b.loadName(&s.Parts[i])
	}
}

// eachNode visits the grid nodes inside a box, border included.
func (b *board) eachNode(r Rect, f func(n int32)) {
	const eps = 1e-6
	for y := int(math.Ceil(r.Y1 - eps)); y <= int(math.Floor(r.Y2+eps)); y++ {
		for x := int(math.Ceil(r.X1 - eps)); x <= int(math.Floor(r.X2+eps)); x++ {
			if n := b.node(Point{x, y}); n >= 0 {
				f(n)
			}
		}
	}
}

func (b *board) loadBody(p *Part) {
	body := p.pose().Body.shift(p.Pos)
	b.eachNode(body.grow(1), func(n int32) { b.soft[n] += costHug })
	b.eachNode(body, func(n int32) { b.block[n] = true })
}

// loadPins blocks the line from each tip to the outline and frees the tip.
func (b *board) loadPins(p *Part) {
	pose := p.pose()
	body := pose.Body.shift(p.Pos)
	for _, pin := range pose.Pins {
		at := pin.At.add(p.Pos)
		tip := b.node(at)
		if tip < 0 {
			continue
		}
		in := pin.Out.opposite()
		q := at
		for k := 0; k < 6; k++ {
			q = q.add(delta[in])
			n := b.node(q)
			if n < 0 {
				break
			}
			b.block[n] = true
			x, y := float64(q.X), float64(q.Y)
			if x >= body.X1 && x <= body.X2 && y >= body.Y1 && y <= body.Y2 {
				break
			}
		}
		b.tipIn[tip] |= in.bit()
		if len(pose.Pins) > 3 || p.Edge {
			b.skew[tip] = 1
		}
		if pin.Net < 0 {
			b.tip[tip] = bareTip
			continue
		}
		if b.tip[tip] == noTip {
			b.netTips[pin.Net] = append(b.netTips[pin.Net], tip)
		}
		b.tip[tip] = int16(pin.Net + netShift)
		if n := b.next(tip, pin.Out); n >= 0 && b.escape[n] == 0 {
			b.escape[n] = int16(pin.Net + netShift)
		}
	}
	// A tip may lie on another pin's line or on an outline; it still has to
	// be reachable.
	for _, pin := range pose.Pins {
		if n := b.node(pin.At.add(p.Pos)); n >= 0 {
			b.block[n] = false
		}
	}
}

// numberBox is where KiCad draws a pin's number: over a level pin, to the left
// of an upright one, halfway between its tip and the part.
func numberBox(pin Pin) Rect {
	in := delta[pin.Out.opposite()]
	x, y := float64(pin.At.X)+float64(in.X), float64(pin.At.Y)+float64(in.Y)
	if pin.Out.horizontal() {
		return Rect{x - 0.7, y - 1.2, x + 0.7, y - 0.1}
	}
	return Rect{x - 1.2, y - 0.7, x - 0.1, y + 0.7}
}

// extent is the box around every part, pins included.
func extent(parts []Part) Rect {
	r := Rect{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}
	for i := range parts {
		r = r.union(parts[i].box())
	}
	return r
}

// box is what a part covers: its outline and its pins.
func (p *Part) box() Rect {
	pose := p.pose()
	r := pose.Body
	for _, pin := range pose.Pins {
		x, y := float64(pin.At.X), float64(pin.At.Y)
		r = r.union(Rect{x, y, x, y})
	}
	return r.shift(p.Pos)
}
