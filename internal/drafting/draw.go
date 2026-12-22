package drafting

import "sort"

// Draw places and wires the sheet. The chosen position and pose of every part
// are left in s.Parts.
func Draw(s *Sheet) Drawing {
	out := Drawing{Tried: arrange(s)}

	b := &board{}
	b.load(s)
	b.reserveTags()
	b.wireAll(finalRounds)
	b.untangle()
	out.Cost = b.total()
	b.raiseFlags()

	for net := range s.Nets {
		out.Wires = append(out.Wires, b.wires(net)...)
		out.Symbols = append(out.Symbols, b.routes[net].symbols...)
	}
	out.Names, _ = b.placeNames()
	out.Labels = b.labels(out.Wires, out.Names)
	for i := range s.Parts {
		p := &s.Parts[i]
		if p.Pos != (Point{}) {
			out.Moved = append(out.Moved, p.Ref)
		}
		if p.Pose != 0 {
			out.Turned = append(out.Turned, p.Ref)
		}
	}
	return out
}

// finalRounds is how often the finished sheet is gone over; it stops earlier
// when a round changes nothing.
const finalRounds = 8

// untangle redraws crossing nets two at a time. Alone, neither can improve:
// the way out of a crossing often needs both to step aside.
func (b *board) untangle() {
	for round := 0; round < 3; round++ {
		better := false
		for _, pair := range b.tangled() {
			before := b.total()
			keep := [2]route{b.lift(pair[0]), b.lift(pair[1])}
			best := before
			for _, first := range [2]int{0, 1} {
				one, two := pair[first], pair[1-first]
				b.wire(one, 0)
				b.wire(two, 0)
				b.redraw(one)
				b.redraw(two)
				cost := b.total()
				r := [2]route{b.lift(pair[0]), b.lift(pair[1])}
				if cost < best {
					best, keep, better = cost, r, true
				}
			}
			b.lay(pair[0], keep[0])
			b.lay(pair[1], keep[1])
		}
		if !better {
			return
		}
		for _, net := range b.order() {
			b.redraw(net)
		}
	}
}

// tangled lists the pairs of nets that cross.
func (b *board) tangled() [][2]int {
	seen := map[[2]int]bool{}
	var out [][2]int
	for n := range b.hn {
		h, v := int(b.hn[n])-netShift, int(b.vn[n])-netShift
		if h < 0 || v < 0 || h == v {
			continue
		}
		p := [2]int{min(h, v), max(h, v)}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i][0] != out[j][0] {
			return out[i][0] < out[j][0]
		}
		return out[i][1] < out[j][1]
	})
	return out
}

// raiseFlags gives every net that asked for one a PWR_FLAG, next to a
// terminal when the net has one: that is where the supply really comes in.
func (b *board) raiseFlags() {
	edge := map[int32]bool{}
	for i := range b.s.Parts {
		p := &b.s.Parts[i]
		if !p.Edge {
			continue
		}
		for _, pin := range p.pose().Pins {
			edge[b.node(pin.At.add(p.Pos))] = true
		}
	}
	for net := range b.s.Nets {
		if !b.s.Nets[net].Flag {
			continue
		}
		groups := b.groups(net)
		sort.SliceStable(groups, func(i, j int) bool {
			return touches(groups[i], edge) && !touches(groups[j], edge)
		})
		for _, g := range groups {
			f, ok := b.search(net, g, goals{flag: true, ceiling: costLabels})
			if !ok {
				continue
			}
			b.apply(net, f.path)
			r := &b.routes[net]
			r.paths = append(r.paths, f.path)
			r.symbols = append(r.symbols, f.symbol)
			b.cover(f.symbol, 1)
			break
		}
	}
}

func touches(nodes []int32, set map[int32]bool) bool {
	for _, n := range nodes {
		if set[n] {
			return true
		}
	}
	return false
}

// groups splits a net into the pieces its wires actually hold together, each
// given as its nodes.
func (b *board) groups(net int) [][]int32 {
	id := int16(net + netShift)
	seen := map[int32]bool{}
	var out [][]int32
	for _, t := range b.netTips[net] {
		if seen[t] {
			continue
		}
		seen[t] = true
		group := []int32{t}
		for i := 0; i < len(group); i++ {
			n := group[i]
			for d := Dir(0); d < 4; d++ {
				if b.arms[n]&d.bit() == 0 || b.axis(d)[n] != id {
					continue
				}
				if to := b.next(n, d); !seen[to] {
					seen[to] = true
					group = append(group, to)
				}
			}
		}
		out = append(out, group)
	}
	return out
}

// wires turns a net's drawing into straight runs, cut wherever something
// joins: KiCad only connects what meets at a wire's end.
func (b *board) wires(net int) []Wire {
	id := int16(net + netShift)
	r := &b.routes[net]
	stands := map[int32]bool{}
	for _, s := range r.symbols {
		stands[b.node(s.At)] = true
	}
	cut := func(n int32) bool {
		return b.tip[n] == id || stands[n] || (b.hn[n] == id && b.vn[n] == id)
	}
	seen := map[int32]bool{}
	var nodes []int32
	for _, p := range r.paths {
		for _, n := range p {
			if !seen[n] {
				seen[n] = true
				nodes = append(nodes, n)
			}
		}
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i] < nodes[j] })

	var out []Wire
	for _, n := range nodes {
		for _, d := range [2]Dir{East, South} {
			if b.axis(d)[n] != id || b.arms[n]&d.bit() == 0 {
				continue
			}
			if b.arms[n]&d.opposite().bit() != 0 && !cut(n) {
				continue // in the middle of a run
			}
			end := b.next(n, d)
			for !cut(end) && b.arms[end]&d.bit() != 0 {
				end = b.next(end, d)
			}
			out = append(out, Wire{A: b.point(n), B: b.point(end), Net: net})
		}
	}
	return out
}
