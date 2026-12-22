// Package drafting draws a schematic the way a person does: it takes parts at
// roughly the right place and the nets between them, slides and turns the
// parts until their pins line up, and wires everything with as few corners as
// the circuit allows.
//
// It knows nothing about KiCad files. The caller hands it geometry and gets
// geometry back, all on an integer grid of Cell millimetres.
//
// One price list (see cost.go) decides everything: a millimetre of wire is
// cheap, a corner costs several, a crossing more, and a pair of name labels
// costs more than almost any wire. Wires, power symbols and the position of
// every part are all chosen by minimising the same sum, so a part moves only
// when the sheet as a whole reads better for it.
package drafting

// Cell is the wiring grid in millimetres: half of KiCad's 2.54 mm placement
// grid, which is the finest pitch its library pins use.
const Cell = 1.27

// Point is a grid position. Y grows downwards, like on the sheet.
type Point struct{ X, Y int }

func (p Point) add(q Point) Point { return Point{p.X + q.X, p.Y + q.Y} }
func (p Point) sub(q Point) Point { return Point{p.X - q.X, p.Y - q.Y} }

// Dir is one of the four directions a wire or a pin can point in.
type Dir uint8

const (
	East Dir = iota
	North
	West
	South
)

var delta = [4]Point{{1, 0}, {0, -1}, {-1, 0}, {0, 1}}

func (d Dir) opposite() Dir    { return (d + 2) & 3 }
func (d Dir) bit() uint8       { return 1 << d }
func (d Dir) horizontal() bool { return d&1 == 0 }

// Rect is a box in grid units. Library outlines do not sit on the grid, so
// its edges are not integers.
type Rect struct{ X1, Y1, X2, Y2 float64 }

func (r Rect) shift(p Point) Rect {
	x, y := float64(p.X), float64(p.Y)
	return Rect{r.X1 + x, r.Y1 + y, r.X2 + x, r.Y2 + y}
}

func (r Rect) grow(m float64) Rect { return Rect{r.X1 - m, r.Y1 - m, r.X2 + m, r.Y2 + m} }

func (r Rect) union(o Rect) Rect {
	return Rect{min(r.X1, o.X1), min(r.Y1, o.Y1), max(r.X2, o.X2), max(r.Y2, o.Y2)}
}

func (r Rect) overlaps(o Rect) bool {
	const eps = 1e-6
	return r.X1 < o.X2-eps && o.X1 < r.X2-eps && r.Y1 < o.Y2-eps && o.Y1 < r.Y2-eps
}

// Pin is one connection point of a part.
type Pin struct {
	Name string // for messages only
	At   Point  // the tip, relative to the part's position
	Out  Dir    // the way a wire leaves it
	Net  int    // index into Sheet.Nets, -1 for a pin on no net
}

// Pose is one way of drawing a part: turned or mirrored.
type Pose struct {
	Pins []Pin
	Body Rect // the drawn outline, pin lines excluded
}

// Part is one symbol on the sheet.
type Part struct {
	Ref   string
	Poses []Pose // the first is the author's
	// TextW and TextH are the size of its reference and value block.
	TextW, TextH float64
	// Numbered parts have their pin numbers drawn along the pins.
	Numbered bool
	// Parent is the part this one was placed next to, -1 for none. A part
	// drags its children along when that is what keeps a cluster together.
	Parent int
	// Block numbers the author's groups; a whole group may move as one.
	Block int
	// Edge marks a terminal: a connector is where a reader enters or leaves
	// the sheet, so it is the place to declare a supply.
	Edge bool

	Pose int   // chosen pose
	Pos  Point // displacement from where the author put it
}

func (p *Part) pose() *Pose { return &p.Poses[p.Pose] }

// NetKind says how a net is allowed to be drawn.
type NetKind uint8

const (
	// Signal nets are one tree of wires, or name labels where a wire would
	// be worse.
	Signal NetKind = iota
	// Power nets may be joined by a power symbol at any number of places.
	Power
	// Tagged nets are drawn with name labels only, because the author asked
	// for it or because their single pin meets another sheet by name.
	Tagged
)

// Net is a set of pins to join.
type Net struct {
	Name string
	Kind NetKind
	// Down is the way a power net's symbol points when it is upright:
	// ground hangs down, a positive supply stands up.
	Down bool
	// SymbolText is the width of the power symbol's name.
	SymbolText float64
	// Flag asks for a PWR_FLAG on the net.
	Flag bool
}

// Sheet is the drawing problem.
type Sheet struct {
	Parts []Part
	Nets  []Net
	// MaxW and MaxH are the usable paper in grid units; going past them is
	// allowed and expensive. Zero means no limit.
	MaxW, MaxH int
}

// Wire is one straight run between two points where something happens: an
// end, a corner, a joint.
type Wire struct {
	A, B Point
	Net  int
}

// Symbol is a power symbol or a PWR_FLAG standing at At and pointing away
// from it in direction Points.
type Symbol struct {
	Net    int
	At     Point
	Points Dir
	Flag   bool
}

// Label is a net name. A label that Joins carries the connection; the others
// only say what a wire is called.
type Label struct {
	Net   int
	At    Point
	Dir   Dir // the way the text runs from At
	Joins bool
}

// Drawing is the finished sheet. The positions and poses of the parts are
// written back into Sheet.Parts.
type Drawing struct {
	Wires   []Wire
	Symbols []Symbol
	Labels  []Label
	Names   []Rect   // where each part's name goes
	Moved   []string // parts not where the author put them
	Turned  []string // parts drawn in another pose than the author's
	Tried   int      // placements priced
	Cost    int      // what the finished sheet costs, for comparing drawings
}
