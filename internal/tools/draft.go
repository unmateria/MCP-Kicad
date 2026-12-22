package tools

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"mcp-kicad/internal/compile"
	"mcp-kicad/internal/drafting"
	"mcp-kicad/internal/place2/metrics"
	"mcp-kicad/internal/place2/textplace"
	"mcp-kicad/internal/sexp"
)

// unitKey names one placed unit of a part.
type unitKey struct {
	ref  string
	unit int
}

// origin is what the source says about a unit's place: its block and the
// unit it was anchored to.
type origin struct {
	block  int
	parent unitKey // zero when it is an anchor itself
}

// pinKey names one pin of one placed unit.
type pinKey struct {
	unitKey
	number string
}

// sheetNet is a net to draw, with its pins resolved to placed units.
type sheetNet struct {
	name   string
	lib    string // power symbol, "" for a signal
	tagged bool   // the source wants name labels only
	pins   []pinKey
}

// origins reads the placement tree out of the source.
func origins(d *compile.Design) map[unitKey]origin {
	out := map[unitKey]origin{}
	for bi, blk := range d.Blocks {
		placed := map[string][]int{} // reference → units declared so far
		for _, s := range blk.Symbols {
			key := unitKey{s.Ref, max(s.Unit, 1)}
			o := origin{block: bi}
			if s.Place != nil {
				ref, rest, _ := strings.Cut(s.Place.At, ".")
				o.parent = unitKey{ref: ref}
				for _, u := range placed[ref] {
					if o.parent.unit == 0 || strings.HasPrefix(rest, fmt.Sprintf("%d.", u)) {
						o.parent.unit = u
					}
				}
			}
			out[key] = o
			placed[s.Ref] = append(placed[s.Ref], key.unit)
		}
	}
	return out
}

// sheetNets lists every net of the sheet: the ones the source declares and
// the ones a stamped template brought along. The template's own wiring is
// taken off the schematic, because the whole sheet is drawn in one go.
func sheetNets(sch *sexp.Schematic, d *compile.Design) ([]sheetNet, error) {
	byName := map[string]*sheetNet{}
	owner := map[pinKey]string{}
	netOf := func(name string) *sheetNet {
		if byName[name] == nil {
			byName[name] = &sheetNet{name: name}
		}
		return byName[name]
	}
	join := func(name string, p pinKey) {
		if owner[p] == "" {
			owner[p] = name
			n := netOf(name)
			n.pins = append(n.pins, p)
		}
	}

	names := make([]string, 0, len(d.Nets))
	for name := range d.Nets {
		names = append(names, name)
	}
	sort.Strings(names)
	syms := sexp.ReadSymbols(sch)
	for _, name := range names {
		for _, decl := range d.Nets[name] {
			p, ok := findPinKey(syms, decl)
			if !ok {
				return nil, fmt.Errorf("net %s: pin %s not found", name, decl)
			}
			join(name, p)
		}
	}

	// What is joined already: a template's inside, and pins that touch.
	for _, t := range sexp.TraceNets(sch) {
		name, lib := t.Name, ""
		var pins []pinKey
		for _, p := range t.Pins {
			if isPowerLib(p.LibID) {
				if p.LibID != "power:PWR_FLAG" {
					lib = p.LibID
				}
				continue
			}
			pins = append(pins, pinKey{unitKey{p.Reference, max(p.Unit, 1)}, p.PinNumber})
		}
		if strings.HasPrefix(name, "Net-(") {
			if len(pins) < 2 {
				continue // a pin nothing is connected to yet
			}
			name = "_" + name // never printed
			for _, p := range pins {
				if owner[p] != "" {
					name = owner[p]
					break
				}
			}
		}
		for _, p := range pins {
			join(name, p)
		}
		if lib != "" && byName[name] != nil {
			byName[name].lib = lib
		}
	}
	sch.RemoveWires()
	sch.RemoveJunctions()
	sch.RemoveLabels()
	sch.RemovePowerSymbols()

	for _, name := range d.LabelNets {
		if n := byName[name]; n != nil {
			n.tagged = true
		}
	}
	for name, n := range byName {
		if lib := d.PowerNets[name]; lib != "" {
			n.lib = lib
		} else if n.lib == "" {
			n.lib = netNameToPowerLibID(name)
		}
	}

	names = names[:0]
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]sheetNet, 0, len(names))
	for _, name := range names {
		out = append(out, *byName[name])
	}
	return out, nil
}

// findPinKey resolves "REF.pin" or "REF.unit.pin", by number or by name.
func findPinKey(syms []sexp.SchematicSymbol, decl string) (pinKey, bool) {
	for _, s := range syms {
		for _, p := range s.Pins {
			if (sexp.PinRef{Reference: s.Reference, PinNumber: p.Number, PinName: p.Name, Unit: s.Unit}).Matches(decl) {
				return pinKey{unitKey{s.Reference, s.Unit}, p.Number}, true
			}
		}
	}
	return pinKey{}, false
}

// draft draws the sheet: it hands the placed symbols and their nets to the
// drafting engine and writes back where everything ended up.
func (e *Env) draft(sch *sexp.Schematic, d *compile.Design, sb *strings.Builder) error {
	nets, err := sheetNets(sch, d)
	if err != nil {
		return err
	}
	syms := sexp.ReadSymbols(sch)
	sheet, err := draftingSheet(syms, nets, origins(d))
	if err != nil {
		return err
	}
	drawing := drafting.Draw(sheet)

	insts := map[unitKey]*sexp.Node{}
	for _, n := range sch.Symbols() {
		if s := readInstance(n); s.ref != "" {
			insts[s] = n
		}
	}
	for i, p := range sheet.Parts {
		s := syms[i]
		if p.Pose != 0 {
			if strings.HasPrefix(s.LibID, "Connector") {
				axis := "y"
				if s.Mirror == "y" {
					axis = ""
				}
				sexp.SetSymbolMirror(insts[unitKey{s.Reference, s.Unit}], axis)
			} else {
				sch.SetSymbolRotation(s.Reference, math.Mod(s.Rotation+180, 360))
			}
		}
		if p.Pos != (drafting.Point{}) {
			sch.MoveSymbolUnit(s.Reference, s.Unit, s.X+float64(p.Pos.X)*drafting.Cell, s.Y+float64(p.Pos.Y)*drafting.Cell)
		}
	}

	placed := sexp.ReadSymbols(sch)
	for i, r := range drawing.Names {
		if r != (drafting.Rect{}) {
			textplace.PutFields(insts[unitKey{syms[i].Reference, syms[i].Unit}], placed[i],
				(r.X1+r.X2)/2*drafting.Cell, (r.Y1+r.Y2)/2*drafting.Cell)
		}
	}

	mm := func(p drafting.Point) (float64, float64) {
		return sexp.Round2(float64(p.X) * drafting.Cell), sexp.Round2(float64(p.Y) * drafting.Cell)
	}
	for _, w := range drawing.Wires {
		x1, y1 := mm(w.A)
		x2, y2 := mm(w.B)
		sch.AddWire(sexp.NewWire(x1, y1, x2, y2))
	}
	power, flags := 0, 0
	for _, s := range drawing.Symbols {
		x, y := mm(s.At)
		libID, ref, value := nets[s.Net].lib, "", ""
		if s.Flag {
			flags++
			libID, ref, value = "power:PWR_FLAG", fmt.Sprintf("#FLG%02d", flags), "PWR_FLAG"
		} else {
			power++
			ref, value = fmt.Sprintf("#PWR%02d", power), strings.TrimPrefix(libID, "power:")
		}
		if err := e.standPowerSymbol(sch, libID, ref, value, x, y, float64(s.Points)*90); err != nil {
			return err
		}
	}
	joins, names := 0, 0
	for _, l := range drawing.Labels {
		x, y := mm(l.At)
		sch.AddLabel(aimedLabel(nets[l.Net].name, x, y, l.Dir))
		sexp.SplitWiresAt(sch, x, y)
		if l.Joins {
			joins++
		} else {
			names++
		}
	}
	fmt.Fprintf(sb, "drawing: %d wire segments, %d power symbols, %d labels that connect, %d net names on wires\n",
		len(drawing.Wires), power, joins, names)
	if len(drawing.Moved)+len(drawing.Turned) > 0 {
		fmt.Fprintf(sb, "layout: ")
		if len(drawing.Moved) > 0 {
			fmt.Fprintf(sb, "slid %s to line their pins up", strings.Join(drawing.Moved, ", "))
		}
		if len(drawing.Turned) > 0 {
			if len(drawing.Moved) > 0 {
				fmt.Fprintf(sb, "; ")
			}
			fmt.Fprintf(sb, "turned %s round", strings.Join(drawing.Turned, ", "))
		}
		fmt.Fprintf(sb, " (%d placements priced)\n", drawing.Tried)
	}
	return nil
}

func readInstance(n *sexp.Node) unitKey {
	k := unitKey{unit: 1}
	if u := sexp.FindList(n, "unit"); u != nil {
		fmt.Sscan(sexp.AtomValue(u, 1), &k.unit)
	}
	for _, p := range sexp.FindAllLists(n, "property") {
		if sexp.StringValue(p, 1) == "Reference" {
			k.ref = sexp.StringValue(p, 2)
		}
	}
	return k
}

// textCells is the drawn width of a string in drafting cells.
func textCells(s string) float64 { return (1.2*float64(len([]rune(s))) + 0.8) / drafting.Cell }

func draftingSheet(syms []sexp.SchematicSymbol, nets []sheetNet, from map[unitKey]origin) (*drafting.Sheet, error) {
	sheet := &drafting.Sheet{
		MaxW: int((paperSizes["A4"].w - 2*sheetMarginMM) / drafting.Cell),
		MaxH: int((paperSizes["A4"].h - 2*sheetMarginMM) / drafting.Cell),
	}
	netOf := map[pinKey]int{}
	for i, n := range nets {
		for _, p := range n.pins {
			netOf[p] = i
		}
	}
	index := map[unitKey]int{}
	units := map[string]int{}
	for i, s := range syms {
		index[unitKey{s.Reference, s.Unit}] = i
		units[s.Reference]++
	}

	types := make([]map[string]bool, len(nets))
	for i := range types {
		types[i] = map[string]bool{}
	}
	for _, s := range syms {
		key := unitKey{s.Reference, s.Unit}
		pose := drafting.Pose{Body: outline(s)}
		// Library parts stack pins of one supply on a single tip and the source
		// names only one of them; the tip belongs to whichever has a net.
		stacked := map[[2]float64]int{}
		for _, p := range s.Pins {
			if net, ok := netOf[pinKey{key, p.Number}]; ok {
				stacked[[2]float64{p.X, p.Y}] = net
			}
		}
		for _, p := range s.Pins {
			at := drafting.Point{X: int(math.Round(p.X / drafting.Cell)), Y: int(math.Round(p.Y / drafting.Cell))}
			if math.Abs(float64(at.X)*drafting.Cell-p.X) > 0.02 || math.Abs(float64(at.Y)*drafting.Cell-p.Y) > 0.02 {
				return nil, fmt.Errorf("pin %s.%s sits at (%.2f, %.2f), off the 1.27 mm grid KiCad wires snap to: "+
					"the library symbol %s needs its pins on the grid", s.Reference, p.Number, p.X, p.Y, s.LibID)
			}
			net, ok := stacked[[2]float64{p.X, p.Y}]
			if !ok {
				net = -1
			} else {
				types[net][p.Electrical] = true
			}
			pose.Pins = append(pose.Pins, drafting.Pin{
				Name: s.Reference + "." + p.Number, At: at,
				Out: drafting.Dir(int(math.Round(p.Direction/90)) & 3), Net: net,
			})
		}
		part := drafting.Part{
			Ref: s.Reference, Poses: []drafting.Pose{pose}, Parent: -1,
			TextW: math.Max(textCells(s.Reference), textCells(s.Value)), TextH: 4.1 / drafting.Cell,
			Edge:     strings.HasPrefix(s.LibID, "Connector"),
			Numbered: !s.HidesPinNumbers,
		}
		if o, ok := from[key]; ok {
			part.Block = o.block
			if pi, ok := index[o.parent]; ok {
				part.Parent = pi
			}
		}
		cx, cy := s.X/drafting.Cell, s.Y/drafting.Cell
		switch {
		case part.Edge && oneColumn(pose.Pins):
			part.Poses = append(part.Poses, flipped(pose, cx, cy, true))
		case len(pose.Pins) == 2 && units[s.Reference] == 1:
			part.Poses = append(part.Poses, flipped(pose, cx, cy, false))
		}
		sheet.Parts = append(sheet.Parts, part)
	}

	for i, n := range nets {
		dn := drafting.Net{Name: n.name}
		switch {
		case n.tagged || (n.lib == "" && len(n.pins) == 1):
			dn.Kind = drafting.Tagged
		case n.lib != "":
			dn.Kind = drafting.Power
			dn.SymbolText = textCells(strings.TrimPrefix(n.lib, "power:"))
			dn.Down = hangsDown(n.lib)
		}
		driven := types[i]["power_out"] || types[i]["output"]
		dn.Flag = !driven && (dn.Kind == drafting.Power || types[i]["power_in"])
		sheet.Nets = append(sheet.Nets, dn)
	}
	return sheet, nil
}

// outline is the box a symbol draws, kept one cell behind its pin tips: some
// parts decorate past them (the light of an LED) and a tip has to stay free.
func outline(s sexp.SchematicSymbol) drafting.Rect {
	x1, y1, x2, y2 := s.GraphicX1, s.GraphicY1, s.GraphicX2, s.GraphicY2
	if !s.HasGraphic {
		x1, y1, x2, y2 = metrics.BodyBBox(s)
	}
	for _, p := range s.Pins {
		switch drafting.Dir(int(math.Round(p.Direction/90)) & 3) {
		case drafting.East:
			x2 = math.Min(x2, p.X-drafting.Cell)
		case drafting.West:
			x1 = math.Max(x1, p.X+drafting.Cell)
		case drafting.North:
			y1 = math.Max(y1, p.Y+drafting.Cell)
		case drafting.South:
			y2 = math.Min(y2, p.Y-drafting.Cell)
		}
	}
	return drafting.Rect{
		X1: math.Min(x1, x2) / drafting.Cell, Y1: math.Min(y1, y2) / drafting.Cell,
		X2: math.Max(x1, x2) / drafting.Cell, Y2: math.Max(y1, y2) / drafting.Cell,
	}
}

// hangsDown says whether a rail is drawn below what it feeds: grounds and
// negative supplies are.
func hangsDown(lib string) bool {
	name := strings.TrimPrefix(lib, "power:")
	return strings.HasPrefix(name, "GND") || strings.HasPrefix(name, "Earth") ||
		strings.HasPrefix(name, "-") || name == "VSS" || name == "VEE"
}

// oneColumn reports whether every pin leaves to the same side, which is what
// makes a mirrored connector read the same as the original.
func oneColumn(pins []drafting.Pin) bool {
	for _, p := range pins {
		if p.Out != pins[0].Out || (p.Out != drafting.East && p.Out != drafting.West) {
			return false
		}
	}
	return len(pins) > 0
}

// flipped is a pose turned half round about its origin, or mirrored left to
// right when mirror is set.
func flipped(p drafting.Pose, cx, cy float64, mirror bool) drafting.Pose {
	x2, y2 := int(math.Round(2*cx)), int(math.Round(2*cy))
	out := drafting.Pose{Body: drafting.Rect{X1: 2*cx - p.Body.X2, Y1: p.Body.Y1, X2: 2*cx - p.Body.X1, Y2: p.Body.Y2}}
	if !mirror {
		out.Body.Y1, out.Body.Y2 = 2*cy-p.Body.Y2, 2*cy-p.Body.Y1
	}
	for _, pin := range p.Pins {
		pin.At.X = x2 - pin.At.X
		if !mirror {
			pin.At.Y = y2 - pin.At.Y
		}
		if !mirror || pin.Out == drafting.East || pin.Out == drafting.West {
			pin.Out = (pin.Out + 2) & 3
		}
		out.Pins = append(out.Pins, pin)
	}
	return out
}

// standPowerSymbol adds a power symbol or a PWR_FLAG whose connection point is
// at (x, y) and whose drawing points along degrees, its name beyond the tip.
func (e *Env) standPowerSymbol(sch *sexp.Schematic, libID, ref, value string, x, y, degrees float64) error {
	if err := e.embedLibSymbol(sch, libID); err != nil {
		return fmt.Errorf("embed %s: %w", libID, err)
	}
	rot := math.Mod(degrees-sexp.PowerSymbolPinAngle(libSymbolDef(sch, libID))+360, 360)
	inst := sexp.NewSymbolInstance(libID, ref, value, "", x, y, rot, 1,
		extractPinNumbers(sch, libID, 1), sch.UUID(), false, false, nil)
	if libID == "power:PWR_FLAG" {
		// It exists for the rules check, not for the reader.
		sexp.HidePropertyText(inst, "Value")
	} else {
		tx, ty, angle := x, y, 0.0
		switch degrees {
		case 90:
			ty -= 3.81
		case 270:
			ty += 3.81
		default:
			reach := 2.54 + (1.2*float64(len([]rune(value)))+0.8)/2
			tx += math.Copysign(reach, math.Cos(degrees*math.Pi/180))
		}
		if rot == 90 || rot == 270 {
			angle = 90 // KiCad adds the symbol's rotation; the name stays level
		}
		for _, p := range sexp.FindAllLists(inst, "property") {
			if at := sexp.FindList(p, "at"); at != nil && sexp.StringValue(p, 1) == "Value" {
				for i, v := range [3]float64{tx, ty, angle} {
					at.Children[i+1] = sexp.Atom(fmt.Sprintf("%.6g", v))
				}
			}
		}
	}
	sch.AddSymbol(inst)
	return nil
}

// aimedLabel is a net label whose text runs from its anchor towards dir.
// KiCad takes the axis from the angle and the way along it from the
// justification.
func aimedLabel(name string, x, y float64, dir drafting.Dir) *sexp.Node {
	n := sexp.NewNetLabel(name, x, y, float64(dir)*90)
	if dir == drafting.West || dir == drafting.South {
		if j := sexp.FindList(sexp.FindList(n, "effects"), "justify"); j != nil {
			j.Children[1] = sexp.Atom("right")
		}
	}
	return n
}
