package drafting

// A part's name — its reference over its value — is drawn beside it. Where it
// goes is decided here, together with the wiring, because a placement is only
// good if the names still have somewhere to go.

// namePlaces lists the boxes a part's name can go in, best first: beside an
// upright two-pin part, above a lying one, and over a corner of anything with
// more pins, where its own pins leave room.
func namePlaces(p *Part) []Rect {
	body := p.pose().Body.shift(p.Pos)
	pins := p.pose().Pins
	cx, cy := (body.X1+body.X2)/2, (body.Y1+body.Y2)/2
	w, h := p.TextW, p.TextH
	at := func(x, y float64) Rect { return Rect{x, y, x + w, y + h} }

	var beside, over []Rect
	for _, gap := range [3]float64{0.8, 1.8, 3.2} {
		beside = append(beside, at(body.X2+gap, cy-h/2), at(body.X1-gap-w, cy-h/2))
		over = append(over, at(cx-w/2, body.Y1-gap-h), at(cx-w/2, body.Y2+gap))
	}
	if len(pins) > 2 || p.Edge {
		var corners []Rect
		for _, gap := range [2]float64{0.6, 1.6} {
			corners = append(corners,
				at(body.X1, body.Y1-gap-h), at(body.X2-w, body.Y1-gap-h),
				at(body.X1, body.Y2+gap), at(body.X2-w, body.Y2+gap),
				at(body.X2+gap, body.Y1-h), at(body.X1-gap-w, body.Y1-h),
				at(body.X2+gap, body.Y2), at(body.X1-gap-w, body.Y2))
		}
		return append(append(over[:2:2], corners...), append(beside, over[2:]...)...)
	}
	for _, pin := range pins {
		if pin.Out.horizontal() {
			return append(over, beside...)
		}
	}
	return append(beside, over...)
}

// placeNames finds a box for every part's name and prices the ones that end up
// on top of something.
func (b *board) placeNames() ([]Rect, int) {
	out := make([]Rect, len(b.s.Parts))
	cost := 0
	for i := range b.s.Parts {
		p := &b.s.Parts[i]
		if p.TextW == 0 {
			continue
		}
		least := 1 << 30
		for rank, r := range namePlaces(p) {
			c := min(rank, 8) * costNamePlace
			b.eachNode(r, func(n int32) {
				if b.block[n] || b.tip[n] != noTip || b.hn[n] != 0 || b.vn[n] != 0 {
					c += costCrowdedName
				}
			})
			if c >= least {
				continue
			}
			for _, others := range [3][]Rect{b.bodies, b.marks, out[:i]} {
				for _, o := range others {
					if r.overlaps(o) {
						c += 4 * costCrowdedName
					}
				}
			}
			if c < least {
				out[i], least = r, c
			}
			if least <= rank*costNamePlace {
				break
			}
		}
		cost += least
	}
	return out, cost
}

// loadName makes wires avoid the first place a part's name fits in.
func (b *board) loadName(p *Part) {
	if p.TextW == 0 {
		return
	}
	for _, r := range namePlaces(p) {
		free := true
		b.eachNode(r, func(n int32) {
			if b.block[n] || b.tip[n] != noTip || b.escape[n] != 0 {
				free = false
			}
		})
		if free {
			b.eachNode(r, func(n int32) { b.soft[n] += costText })
			return
		}
	}
}
