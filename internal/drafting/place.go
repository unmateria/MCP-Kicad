package drafting

import (
	"runtime"
	"slices"
	"sort"
	"sync"
)

const (
	maxRounds = 120 // moves kept, at most
	batchSize = 48  // moves priced with the real router at a time
	maxBatch  = 6   // batches tried before a round counts as fruitless
	maxSlide  = 60  // cells a move may shift a part
)

// move is one edit of the placement: some parts slide together, or one part
// is drawn in its other pose.
type move struct {
	parts []int
	by    Point
	turn  bool
	guess int  // estimated change in cost, for ranking
	opens bool // pushes one side of the sheet away from the other
}

// arrange slides and turns parts for as long as the sheet gets cheaper. Every
// candidate is priced by actually wiring the sheet, never by a formula alone:
// a formula ranks them, the router decides.
func arrange(s *Sheet) (tried int) {
	workers := max(1, min(runtime.NumCPU()-2, 12))
	boards := make([]*board, workers)
	for i := range boards {
		boards[i] = &board{}
	}
	best := boards[0].evaluate(s)
	for round := 0; round < maxRounds; round++ {
		boards[0].evaluate(s)
		moves := s.moves(boards[0].cramped())
		found := false
		for k := 0; k < maxBatch && k*batchSize < len(moves); k++ {
			batch := moves[k*batchSize : min((k+1)*batchSize, len(moves))]
			costs := make([]int, len(batch))
			var wg sync.WaitGroup
			for w := range boards {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for i := w; i < len(batch); i += workers {
						trial := *s
						trial.Parts = slices.Clone(s.Parts)
						trial.apply(batch[i])
						costs[i] = boards[w].evaluate(&trial)
					}
				}()
			}
			wg.Wait()
			tried += len(batch)
			pick := -1
			for i, c := range costs {
				if c < best {
					best, pick = c, i
				}
			}
			if pick >= 0 {
				s.apply(batch[pick])
				found = true
				break
			}
		}
		if !found {
			break
		}
	}
	return tried
}

func (s *Sheet) apply(m move) {
	for _, i := range m.parts {
		p := &s.Parts[i]
		p.Pos = p.Pos.add(m.by)
		if m.turn {
			p.Pose = (p.Pose + 1) % len(p.Poses)
		}
	}
}

// evaluate prices a placement: the wiring it leads to plus what the reader
// pays for the layout itself.
func (b *board) evaluate(s *Sheet) int {
	b.load(s)
	b.reserveTags()
	b.wireAll(1)
	b.raiseFlags()
	_, names := b.placeNames()
	return b.total() + names + b.tagCost() + s.layoutCost()
}

// layoutCost prices the placement alone: how far it strayed from what the
// author wrote, measured between a part and the one it was placed next to,
// and how much paper it takes.
func (s *Sheet) layoutCost() int {
	cost := 0
	for i := range s.Parts {
		p := &s.Parts[i]
		off, each := p.Pos, costBlockMoved
		if p.Parent >= 0 {
			off, each = off.sub(s.Parts[p.Parent].Pos), costMoved
			if off != (Point{}) {
				cost += costShifted
			}
		}
		cost += each * (abs(off.X) + abs(off.Y))
		if p.Pose != 0 {
			cost += costTurned
		}
	}
	e := extent(s.Parts)
	w, h := int(e.X2-e.X1), int(e.Y2-e.Y1)
	cost += costSpread * (w + h)
	if s.MaxW > 0 {
		cost += costOffPaper * (max(0, w+4-s.MaxW) + max(0, h+8-s.MaxH))
	}
	return cost
}

func abs(v int) int { return max(v, -v) }

// link estimates the wire between two pins on open paper.
func link(a, b Pin, at, bt Point) int {
	v := bt.sub(at)
	if v == (Point{}) {
		return 0
	}
	along := func(d Dir, v Point) int { return delta[d].X*v.X + delta[d].Y*v.Y }
	back := Point{-v.X, -v.Y}
	bends := 2
	switch {
	case b.Out == a.Out.opposite():
		switch {
		case along(a.Out, v) <= 0:
			bends = 3
		case v.X == 0 || v.Y == 0:
			bends = 0
		}
	case b.Out != a.Out:
		bends = 3
		if along(a.Out, v) >= 0 && along(b.Out, back) >= 0 {
			bends = 1
		}
	}
	return costStep*(abs(v.X)+abs(v.Y)) + costBend*bends
}

type netPin struct {
	part int
	pin  Pin
	at   Point
}

// pins lists every net's pins where they are now.
func (s *Sheet) pins() [][]netPin {
	out := make([][]netPin, len(s.Nets))
	for i := range s.Parts {
		p := &s.Parts[i]
		for _, pin := range p.pose().Pins {
			if pin.Net >= 0 && s.Nets[pin.Net].Kind != Tagged {
				out[pin.Net] = append(out[pin.Net], netPin{i, pin, pin.At.add(p.Pos)})
			}
		}
	}
	return out
}

// guess estimates the wiring of the sheet: a tree per signal net over the
// links between its pins.
func guess(s *Sheet, nets [][]netPin) int {
	sum := 0
	for net, pins := range nets {
		if s.Nets[net].Kind != Signal || len(pins) < 2 {
			continue
		}
		dist := make([]int, len(pins))
		for i := 1; i < len(pins); i++ {
			dist[i] = link(pins[0].pin, pins[i].pin, pins[0].at, pins[i].at)
		}
		in := make([]bool, len(pins))
		in[0] = true
		for range len(pins) - 1 {
			next := -1
			for i := range pins {
				if !in[i] && (next < 0 || dist[i] < dist[next]) {
					next = i
				}
			}
			in[next] = true
			sum += min(dist[next], costLabels)
			for i := range pins {
				if !in[i] {
					dist[i] = min(dist[i], link(pins[next].pin, pins[i].pin, pins[next].at, pins[i].at))
				}
			}
		}
	}
	return sum
}

// cramped reports whether some wire did not fit and became labels.
func (b *board) cramped() bool {
	for i := range b.routes {
		if len(b.routes[i].pieces) > 1 || len(b.routes[i].bare) > 0 {
			return true
		}
	}
	return false
}

// moves lists the edits worth pricing, most promising first. On a cramped
// sheet those are the ones that make room: the estimate cannot see that a
// wire has no way through, so they are put in front by hand.
func (s *Sheet) moves(cramped bool) []move {
	nets := s.pins()
	now := guess(s, nets) + s.layoutCost()

	var out []move
	seen := map[string]bool{}
	consider := func(m move) {
		if m.by.X&1 != 0 || m.by.Y&1 != 0 || abs(m.by.X) > maxSlide || abs(m.by.Y) > maxSlide {
			return // pins stay on the 2.54 mm grid
		}
		key := moveKey(m)
		if seen[key] {
			return
		}
		seen[key] = true
		trial := *s
		trial.Parts = slices.Clone(s.Parts)
		trial.apply(m)
		if !trial.legal(m.parts) {
			return
		}
		m.guess = guess(&trial, trial.pins()) + trial.layoutCost() - now
		if cramped && m.opens {
			m.guess -= costLabels
		}
		out = append(out, m)
	}

	for i := range s.Parts {
		if len(s.Parts[i].Poses) > 1 {
			consider(move{parts: []int{i}, turn: true})
		}
	}
	sets, halves := s.clusters()
	for si, set := range sets {
		in := make([]bool, len(s.Parts))
		for _, i := range set {
			in[i] = true
		}
		for d := range delta {
			for _, k := range [5]int{2, 4, 6, 8, 12} {
				away := si >= halves && (Dir(d) == East || Dir(d) == South)
				consider(move{parts: set, by: Point{delta[d].X * k, delta[d].Y * k}, opens: away})
			}
		}
		for net, pins := range nets {
			if s.Nets[net].Kind == Power && len(pins) > 4 {
				continue
			}
			for _, p := range pins {
				if !in[p.part] {
					continue
				}
				for _, q := range pins {
					if in[q.part] {
						continue
					}
					v := q.at.sub(p.at)
					consider(move{parts: set, by: Point{0, v.Y}})
					consider(move{parts: set, by: Point{v.X, 0}})
					if p.pin.Out == q.pin.Out.opposite() {
						for _, k := range [3]int{4, 8, 14} {
							o := delta[q.pin.Out]
							consider(move{parts: set, by: v.add(Point{o.X * k, o.Y * k})})
						}
					}
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].guess < out[j].guess })
	return out
}

func moveKey(m move) string {
	key := make([]byte, 0, 2*len(m.parts)+3)
	for _, i := range m.parts {
		key = append(key, byte(i), byte(i>>8))
	}
	t := byte(0)
	if m.turn {
		t = 1
	}
	return string(append(key, byte(m.by.X), byte(m.by.Y), t))
}

// clusters lists the sets of parts worth sliding as one: each part alone, with
// everything placed off it, each block, and everything to one side of a line —
// which is how a crowded sheet is opened up and a loose one closed. Those last
// ones start at index halves.
func (s *Sheet) clusters() (out [][]int, halves int) {
	seen := map[string]bool{}
	add := func(set []int) {
		if len(set) == 0 || len(set) == len(s.Parts) {
			return
		}
		if key := moveKey(move{parts: set}); !seen[key] {
			seen[key] = true
			out = append(out, set)
		}
	}
	for i := range s.Parts {
		add([]int{i})
	}
	for i := range s.Parts {
		set := []int{}
		for j := range s.Parts {
			for k := j; k >= 0; k = s.Parts[k].Parent {
				if k == i {
					set = append(set, j)
					break
				}
			}
		}
		add(set)
	}
	blocks := map[int][]int{}
	last := 0
	for i := range s.Parts {
		blocks[s.Parts[i].Block] = append(blocks[s.Parts[i].Block], i)
		last = max(last, s.Parts[i].Block)
	}
	for k := 0; k <= last; k++ {
		add(blocks[k])
	}
	halves = len(out)
	for _, edge := range [2]func(Rect) float64{
		func(r Rect) float64 { return r.X1 },
		func(r Rect) float64 { return r.Y1 },
	} {
		for i := range s.Parts {
			line := edge(s.Parts[i].box())
			set := []int{}
			for j := range s.Parts {
				if edge(s.Parts[j].box()) >= line {
					set = append(set, j)
				}
			}
			add(set)
		}
	}
	return out, halves
}

// legal reports whether the parts that moved keep clear of the ones that did
// not: two cells between them, so a wire can always get out.
func (s *Sheet) legal(moved []int) bool {
	in := make([]bool, len(s.Parts))
	for _, i := range moved {
		in[i] = true
	}
	boxes := make([]Rect, len(s.Parts))
	for i := range s.Parts {
		boxes[i] = s.Parts[i].box().grow(1)
	}
	for _, i := range moved {
		for j := range s.Parts {
			if !in[j] && boxes[i].overlaps(boxes[j]) {
				return false
			}
		}
	}
	return true
}
