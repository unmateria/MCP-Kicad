package drafting

// The price list. The unit is a tenth of a grid cell of straight wire, so
// costStep is what 1.27 mm of wire costs.
//
// The proportions carry the taste: a reader follows a long straight wire
// without noticing its length, loses the thread at every corner, stops at a
// crossing to check it is not a joint, and at a label has to go and look for
// the other end.
const (
	costStep  = 10
	costBend  = 60
	costCross = 70
	costTee   = 15
	costFour  = 60 // on top of costTee: a four-way joint is easily misread

	// costSkew is added when a wire leaves an IC or connector pin sideways,
	// hugging the row of pins instead of going out from it.
	costSkew = 40

	costTight  = 8  // per cell, running one cell beside another net's wire
	costHug    = 4  // per cell, running right beside a part
	costText   = 6  // per cell, over the place a part's name wants
	costEscape = 25 // crossing right in front of another net's pin
	costOdd    = 1  // per cell, off the 2.54 mm grid

	// costSymbol is what one more power symbol costs: pins of a supply that
	// a straight wire this long would join share one symbol.
	costSymbol   = 190
	costSideways = 60  // a power symbol lying on its side
	costUpturned = 220 // a ground pointing up, a supply pointing down
	costStub     = 10  // a power symbol only one cell away from its pin

	// costLabels is what replacing one wire with a pair of name labels
	// costs. It is also the most a wire may cost before the labels win.
	costLabels = 2000

	costCrowdedName = 70 // per cell of a part's name lying on something else
	costNamePlace   = 4  // per step down the list of places a name can go
	costShifted     = 30 // for a part not where its neighbour expects it: rows stay rows
	costMoved       = 8  // per cell of that
	costBlockMoved  = 2  // per cell a whole block slides
	costTurned      = 6  // for a part not in the author's pose
	costOffPaper    = 60 // per cell past the usable paper
	costSpread      = 3  // per cell of the drawing's width plus height
)
