package tools

import "testing"

func TestDetectPowerRailsGroupsAlignedPins(t *testing.T) {
	pins := []pinPos{
		{ref: "C1.1", x: 10, y: 50, dir: 90},
		{ref: "C2.1", x: 20, y: 50, dir: 90},
		{ref: "C3.1", x: 30, y: 50, dir: 90},
		{ref: "J1.1", x: 100, y: 80, dir: 0},  // wrong direction: loose
		{ref: "C9.1", x: 200, y: 50, dir: 90}, // too far: loose
	}
	groups, loose := detectPowerRails(pins)
	if len(groups) != 1 || len(groups[0].pins) != 3 {
		t.Fatalf("groups = %+v", groups)
	}
	if len(loose) != 2 {
		t.Fatalf("loose = %+v", loose)
	}
	if got := groups[0].trunkY(); got != 50-railStub {
		t.Errorf("trunkY = %v, want %v", got, 50-railStub)
	}
}

// Two pins are not a rail: the per-pin policy stays for them.
func TestDetectPowerRailsNeedsThree(t *testing.T) {
	pins := []pinPos{
		{ref: "C1.1", x: 10, y: 50, dir: 90},
		{ref: "C2.1", x: 20, y: 50, dir: 90},
	}
	groups, loose := detectPowerRails(pins)
	if len(groups) != 0 || len(loose) != 2 {
		t.Fatalf("groups=%+v loose=%+v", groups, loose)
	}
}
