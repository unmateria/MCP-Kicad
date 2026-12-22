package drafting

import "sort"

// Label text, in grid units. KiCad writes a label's text just above its
// anchor, about 1.2 mm per character.
const (
	labelHeight = 1.5
	labelChar   = 0.95
	labelPad    = 0.6
)

func labelWidth(name string) float64 { return labelChar*float64(len([]rune(name))) + labelPad }

// labelBox is where a label's text is drawn.
func labelBox(name string, at Point, dir Dir) Rect {
	x, y, w := float64(at.X), float64(at.Y), labelWidth(name)
	switch dir {
	case West:
		return Rect{x - w, y - labelHeight, x, y}
	case North:
		return Rect{x - labelHeight, y - w, x, y}
	case South:
		return Rect{x - labelHeight, y, x, y + w}
	}
	return Rect{x, y - labelHeight, x + w, y}
}

// reserveTags keeps everything else off the names of the nets drawn with
// labels only.
func (b *board) reserveTags() {
	b.tags = b.tags[:0]
	for net := range b.s.Nets {
		if b.s.Nets[net].Kind != Tagged {
			continue
		}
		for _, t := range b.netTips[net] {
			r := labelBox(b.s.Nets[net].Name, b.point(t), b.outward(t))
			b.eachNode(r, func(n int32) { b.soft[n] += 4 * costText })
			b.tags = append(b.tags, r)
		}
	}
	b.marks = append(b.marks, b.tags...)
}

// tagCost prices the names of label-only nets that lie on something.
func (b *board) tagCost() int {
	cost := 0
	for i, r := range b.tags {
		for _, others := range [2][]Rect{b.bodies, b.tags[:i]} {
			for _, o := range others {
				if r.overlaps(o) {
					cost += 4 * costCrowdedName
				}
			}
		}
	}
	return cost
}

// outward is the way a wire would leave a pin.
func (b *board) outward(tip int32) Dir {
	for d := Dir(0); d < 4; d++ {
		if b.tipIn[tip]&d.bit() != 0 {
			return d.opposite()
		}
	}
	return East
}

// labels names the nets: at every end a label has to join, and once on each
// wired net that has a run long enough to carry its name.
func (b *board) labels(wires []Wire, names []Rect) []Label {
	taken := append([]Rect(nil), names...)
	runs := make([][]Wire, len(b.s.Nets))
	for _, w := range wires {
		if w.A.Y == w.B.Y {
			runs[w.Net] = append(runs[w.Net], w)
		}
	}

	var out []Label
	add := func(l Label) {
		out = append(out, l)
		taken = append(taken, labelBox(b.s.Nets[l.Net].Name, l.At, l.Dir))
	}
	atTip := func(net int, tip int32) {
		add(Label{Net: net, At: b.point(tip), Dir: b.outward(tip), Joins: true})
	}
	for net := range b.s.Nets {
		r := &b.routes[net]
		switch b.s.Nets[net].Kind {
		case Tagged:
			for _, t := range b.netTips[net] {
				atTip(net, t)
			}
		case Power:
			for _, t := range r.bare {
				atTip(net, t)
			}
		case Signal:
			if len(r.pieces) < 2 {
				continue
			}
			for _, piece := range r.pieces {
				if at, ok := b.onRun(net, runsTouching(b, net, piece, runs[net]), taken); ok {
					add(Label{Net: net, At: at, Dir: East, Joins: true})
				} else {
					atTip(net, piece[0])
				}
			}
		}
	}
	for net := range b.s.Nets {
		n := &b.s.Nets[net]
		if n.Kind != Signal || n.Name == "" || n.Name[0] == '_' || len(b.routes[net].pieces) != 1 {
			continue
		}
		if at, ok := b.onRun(net, runs[net], taken); ok {
			add(Label{Net: net, At: at, Dir: East})
		}
	}
	return out
}

// runsTouching keeps the horizontal runs that belong to the piece of a net
// holding the given pins.
func runsTouching(b *board, net int, piece []int32, runs []Wire) []Wire {
	in := map[int32]bool{}
	for _, g := range b.groups(net) {
		for _, n := range g {
			if n == piece[0] {
				for _, m := range g {
					in[m] = true
				}
				break
			}
		}
	}
	var out []Wire
	for _, w := range runs {
		if in[b.node(w.A)] {
			out = append(out, w)
		}
	}
	return out
}

// onRun finds a place for a net's name on one of its horizontal runs: the
// text has to fit on the wire it names and clear everything else.
func (b *board) onRun(net int, runs []Wire, taken []Rect) (Point, bool) {
	name := b.s.Nets[net].Name
	w := labelWidth(name)
	sorted := append([]Wire(nil), runs...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].B.X-sorted[i].A.X > sorted[j].B.X-sorted[j].A.X
	})
	for _, run := range sorted {
		for x := run.A.X; float64(x)+w <= float64(run.B.X); x++ {
			at := Point{x, run.A.Y}
			if b.clearFor(labelBox(name, at, East), run.A.Y, taken) {
				return at, true
			}
		}
	}
	return Point{}, false
}

// clearFor reports whether text can be written in a box standing on row y.
func (b *board) clearFor(r Rect, y int, taken []Rect) bool {
	for _, others := range [3][]Rect{taken, b.bodies, b.marks} {
		for _, o := range others {
			if r.overlaps(o) {
				return false
			}
		}
	}
	ok := true
	b.eachNode(r, func(n int32) {
		if b.block[n] || b.tip[n] != noTip || b.boxes[n] != 0 {
			ok = false
		}
		row := b.point(n).Y
		if row != y && (b.hn[n] != 0 || b.vn[n] != 0) {
			ok = false
		}
		if row == y && b.vn[n] != 0 && b.arms[n]&North.bit() != 0 {
			ok = false
		}
	})
	return ok
}
