package drafting

import (
	"fmt"
	"math/rand"
	"reflect"
	"testing"
)

// lying is a two-pin part drawn level, its pins at x-3 and x+3.
func lying(ref string, x, y, a, b int) Part {
	pose := func(west, east int, first, second string) Pose {
		return Pose{
			Pins: []Pin{{ref + first, Point{x - 3, y}, West, west}, {ref + second, Point{x + 3, y}, East, east}},
			Body: Rect{float64(x) - 2, float64(y) - 0.8, float64(x) + 2, float64(y) + 0.8},
		}
	}
	return Part{Ref: ref, Parent: -1, TextW: 3, TextH: 3, Poses: []Pose{pose(a, b, ".1", ".2"), pose(b, a, ".2", ".1")}}
}

// upright is a two-pin part drawn standing, its pins at y-3 and y+3.
func upright(ref string, x, y, a, b int) Part {
	pose := func(north, south int, first, second string) Pose {
		return Pose{
			Pins: []Pin{{ref + first, Point{x, y - 3}, North, north}, {ref + second, Point{x, y + 3}, South, south}},
			Body: Rect{float64(x) - 0.8, float64(y) - 2, float64(x) + 0.8, float64(y) + 2},
		}
	}
	return Part{Ref: ref, Parent: -1, TextW: 3, TextH: 3, Poses: []Pose{pose(a, b, ".1", ".2"), pose(b, a, ".2", ".1")}}
}

// chip has n pins on each side, two cells apart, on the given nets.
func chip(ref string, x, y int, west, east []int) Part {
	h := max(len(west), len(east))
	p := Pose{Body: Rect{float64(x) - 5, float64(y) - 1, float64(x) + 5, float64(y + 2*h - 1)}}
	for i, n := range west {
		p.Pins = append(p.Pins, Pin{fmt.Sprintf("%s.w%d", ref, i), Point{x - 7, y + 2*i}, West, n})
	}
	for i, n := range east {
		p.Pins = append(p.Pins, Pin{fmt.Sprintf("%s.e%d", ref, i), Point{x + 7, y + 2*i}, East, n})
	}
	return Part{Ref: ref, Parent: -1, TextW: 4, TextH: 3, Numbered: true, Poses: []Pose{p}}
}

func signals(n int) []Net {
	out := make([]Net, n)
	for i := range out {
		out[i].Name = fmt.Sprintf("N%d", i)
	}
	return out
}

// check re-reads a drawing from its bare geometry, sharing nothing with the
// router: what KiCad would find joined must be exactly the nets, and no wire
// may run through a part or over somebody else's pin.
func check(t *testing.T, s *Sheet, d Drawing) {
	t.Helper()
	parent := map[Point]Point{}
	var find func(Point) Point
	find = func(p Point) Point {
		if q, ok := parent[p]; ok && q != p {
			r := find(q)
			parent[p] = r
			return r
		}
		parent[p] = p
		return p
	}
	join := func(a, b Point) { parent[find(a)] = find(b) }
	inside := func(w Wire, p Point) bool { // strictly between the ends
		if w.A.Y == w.B.Y {
			return p.Y == w.A.Y && p.X > w.A.X && p.X < w.B.X
		}
		return p.X == w.A.X && p.Y > w.A.Y && p.Y < w.B.Y
	}

	ends := map[Point]int{}
	for _, w := range d.Wires {
		if w.A.X != w.B.X && w.A.Y != w.B.Y {
			t.Errorf("slanted wire %+v", w)
		}
		join(w.A, w.B)
		ends[w.A], ends[w.B] = w.Net, w.Net
	}
	for _, w := range d.Wires {
		for p := range ends {
			if inside(w, p) {
				t.Errorf("%+v runs over the end of a wire of net %d at %v", w, ends[p], p)
			}
		}
	}
	byName := map[int]Point{} // power symbols and labels join by name
	for _, y := range d.Symbols {
		if y.Flag {
			continue
		}
		if p, ok := byName[y.Net]; ok {
			join(y.At, p)
		}
		byName[y.Net] = y.At
	}
	for _, l := range d.Labels {
		if !l.Joins {
			continue
		}
		at := l.At
		for _, w := range d.Wires {
			if inside(w, at) {
				at = w.A
			}
		}
		if p, ok := byName[l.Net]; ok {
			join(at, p)
		}
		byName[l.Net] = at
	}

	root := map[Point]int{}
	home := map[int]Point{}
	for i := range s.Parts {
		p := &s.Parts[i]
		body := p.pose().Body.shift(p.Pos).grow(-0.05)
		for _, w := range d.Wires {
			if body.overlaps(Rect{float64(w.A.X) - 0.01, float64(w.A.Y) - 0.01, float64(w.B.X) + 0.01, float64(w.B.Y) + 0.01}) {
				t.Errorf("%+v runs through %s", w, p.Ref)
			}
		}
		for _, pin := range p.pose().Pins {
			at := pin.At.add(p.Pos)
			for _, w := range d.Wires {
				if inside(w, at) {
					t.Errorf("%+v runs over pin %s", w, pin.Name)
				}
			}
			if pin.Net < 0 {
				if _, touched := ends[at]; touched {
					t.Errorf("a wire ends on unused pin %s", pin.Name)
				}
				continue
			}
			r := find(at)
			if other, ok := root[r]; ok && other != pin.Net {
				t.Errorf("nets %d and %d are shorted at %s", other, pin.Net, pin.Name)
			}
			root[r] = pin.Net
			if h, ok := home[pin.Net]; ok && find(h) != r {
				t.Errorf("%s is not joined to its net %d", pin.Name, pin.Net)
			}
			home[pin.Net] = at
		}
	}
}

func corners(d Drawing) int {
	h, v := map[Point]bool{}, map[Point]bool{}
	for _, w := range d.Wires {
		m := h
		if w.A.X == w.B.X {
			m = v
		}
		m[w.A], m[w.B] = true, true
	}
	n := 0
	for p := range h {
		if v[p] {
			n++
		}
	}
	return n
}

// Two parts a little out of line are slid level instead of joined by a wire
// with a step in it.
func TestPartsLineUp(t *testing.T) {
	s := &Sheet{Parts: []Part{lying("R1", 0, 0, -1, 0), lying("R2", 20, 4, 0, -1)}, Nets: signals(1)}
	d := Draw(s)
	check(t, s, d)
	if len(d.Wires) != 1 || corners(d) != 0 {
		t.Errorf("want one straight wire, got %+v", d.Wires)
	}
}

// A part put back to front is turned round, not lassoed by its wire.
func TestBackwardsPartIsTurned(t *testing.T) {
	s := &Sheet{Parts: []Part{chip("U1", 0, 0, nil, []int{0, -1}), lying("R1", 22, 0, 1, 0), lying("R2", 40, 0, 1, -1)}, Nets: signals(2)}
	d := Draw(s)
	check(t, s, d)
	if s.Parts[1].Pose != 1 || corners(d) != 0 {
		t.Errorf("want R1 turned and no corners: turned %v, %d corners", d.Turned, corners(d))
	}
}

// Capacitors along a supply hang off one straight wire: no stubs up and down.
func TestRowHangsOffAStraightWire(t *testing.T) {
	s := &Sheet{
		Parts: []Part{lying("J1", 0, 0, -1, 0), upright("C1", 12, 3, 0, 1), upright("C2", 24, 3, 0, 1), chip("U1", 45, 0, []int{0}, []int{-1})},
		Nets:  []Net{{Name: "VIN"}, {Name: "GND", Kind: Power, Down: true, SymbolText: 3.4}},
	}
	d := Draw(s)
	check(t, s, d)
	for _, w := range d.Wires {
		if w.Net == 0 && w.A.Y != w.B.Y {
			t.Errorf("the supply wire leaves its line: %+v", w)
		}
	}
	for _, y := range d.Symbols {
		if y.Points != South {
			t.Errorf("a ground points %d", y.Points)
		}
	}
}

// Whatever the sheet, the drawing joins exactly what the nets say, and the
// same sheet is always drawn the same way.
func TestAnySheetIsDrawnRight(t *testing.T) {
	for seed := int64(1); seed <= 40; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			build := func() *Sheet {
				r := rand.New(rand.NewSource(seed))
				nets := 3 + r.Intn(6)
				s := &Sheet{Nets: signals(nets), MaxW: 200, MaxH: 140}
				for i := range s.Nets {
					if r.Intn(4) == 0 {
						s.Nets[i].Kind, s.Nets[i].Down, s.Nets[i].SymbolText = Power, r.Intn(2) == 0, 3.4
						s.Nets[i].Flag = r.Intn(2) == 0
					} else if r.Intn(8) == 0 {
						s.Nets[i].Kind = Tagged
					}
				}
				pick := func() int { return r.Intn(nets+1) - 1 }
				for i := range 3 + r.Intn(8) {
					x, y := 24*(i%4)+2*r.Intn(4), 20*(i/4)+2*r.Intn(3)
					switch r.Intn(3) {
					case 0:
						s.Parts = append(s.Parts, lying(fmt.Sprintf("R%d", i), x, y, pick(), pick()))
					case 1:
						s.Parts = append(s.Parts, upright(fmt.Sprintf("C%d", i), x, y, pick(), pick()))
					default:
						s.Parts = append(s.Parts, chip(fmt.Sprintf("U%d", i), x, y, []int{pick(), pick(), pick()}, []int{pick(), pick()}))
					}
					s.Parts[i].Block = i / 4
					if i%4 > 0 {
						s.Parts[i].Parent = i - 1
					}
				}
				return s
			}
			s := build()
			d := Draw(s)
			check(t, s, d)
			if again := Draw(build()); !reflect.DeepEqual(d, again) {
				t.Error("drawn differently the second time")
			}
		})
	}
}
