package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mcp-kicad/internal/compile"
	"mcp-kicad/internal/config"
	"mcp-kicad/internal/place2/gate"
	"mcp-kicad/internal/place2/metrics"
	"mcp-kicad/internal/place2/textplace"
	"mcp-kicad/internal/sexp"
)

// tidyEnv builds an Env against the installed KiCad. The geometry pipeline
// needs the real symbol libraries; it does not need kicad-cli.
func tidyEnv(t *testing.T) *Env {
	t.Helper()
	cli := config.DetectKicadCLI()
	if cli == "" {
		t.Skip("KiCad not installed")
	}
	root := filepath.Dir(filepath.Dir(cli))
	return &Env{
		KicadSymbols:    filepath.Join(root, "share", "kicad", "symbols"),
		KicadFootprints: filepath.Join(root, "share", "kicad", "footprints"),
	}
}

func loadDesign(t *testing.T, name string) *compile.Design {
	t.Helper()
	d, err := compile.ParseDesignFile(filepath.Join("..", "..", "docs", "compiler", name))
	if err != nil {
		t.Skipf("%s: %v", name, err)
	}
	return d
}

// limits holds each reference design to how well it is drawn today. Lower a
// number when the drawing gets better; raising one means it got worse, so
// look at the picture before doing it.
var limits = map[string]struct{ corners, textOverlaps int }{
	"buck_mc34063a":          {11, 1},
	"contador_9_0":           {33, 1},
	"demo_buck_converter":    {9, 0},
	"demo_full_board":        {15, 0},
	"demo_mcu_i2c":           {11, 2},
	"demo_voltage_regulator": {5, 0},
	"greenhouse_controller":  {32, 2},
	"hbridge_dc_motor":       {15, 0},
	"led_18650":              {3, 0},
	"ne5532_buf":             {12, 0},
	"ne555_astable":          {9, 1},
	"opto_relay_driver":      {10, 2},
	"psu_12v_dual":           {20, 0},
}

// Every reference circuit is drawn with wires alone: no net depends on a pair
// of labels, no wire breaks a geometric rule, and the netlist is the one the
// source declares.
func TestCorpusIsWiredNotLabelled(t *testing.T) {
	e := tidyEnv(t)
	files, _ := filepath.Glob(filepath.Join("..", "..", "docs", "compiler", "*.design.json"))
	if len(files) != len(limits) {
		t.Errorf("%d designs on disk, %d with limits", len(files), len(limits))
	}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".design.json")
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := loadDesign(t, name+".design.json")
			sch, report, defects, err := e.buildSchematic(d)
			if err != nil {
				t.Fatal(err)
			}
			if len(defects) > 0 {
				t.Errorf("netlist: %v", defects)
			}
			if v := gate.Check(sch); len(v) > 0 {
				t.Errorf("geometry: %+v", v)
			}
			if !strings.Contains(report, " 0 labels that connect") {
				t.Errorf("some net is joined by labels:\n%s", report)
			}
			lim := limits[name]
			if got := metrics.Compute(sch).BendCount; got > lim.corners {
				t.Errorf("%d corners, want at most %d", got, lim.corners)
			}
			if got := textplace.Collisions(sch); len(got) > lim.textOverlaps {
				t.Errorf("%d texts overlap something, want at most %d: %v", len(got), lim.textOverlaps, got)
			}
		})
	}
}

// Supplies stand up and grounds hang down, whichever way the pin they serve
// points, except where nothing else fits.
func TestPowerSymbolsStandUpright(t *testing.T) {
	e := tidyEnv(t)
	sch, _, _, err := e.buildSchematic(loadDesign(t, "demo_full_board.design.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sexp.ReadSymbols(sch) {
		if isPowerLib(s.LibID) && s.LibID != "power:PWR_FLAG" && s.Rotation != 0 {
			t.Errorf("%s (%s) is turned %v°", s.Reference, s.LibID, s.Rotation)
		}
	}
}

// The netlist KiCad reads back from the file is the declared one. The control
// moves one pin to another net in the source and must be caught: a check that
// cannot fail proves nothing.
func TestKiCadReadsTheDeclaredNetlist(t *testing.T) {
	e := tidyEnv(t)
	e.KicadCLI = config.DetectKicadCLI()
	d := loadDesign(t, "hbridge_dc_motor.design.json")
	sch, _, _, err := e.buildSchematic(d)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "x.kicad_sch")
	if err := os.WriteFile(path, []byte(sch.Serialize()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.verifyWithKiCad(path, d); err != nil {
		t.Errorf("KiCad disagrees: %v", err)
	}
	d.Nets["OUT_A"], d.Nets["OUT_B"] = []string{"Q1.D", "Q3.D", "J2.2"}, []string{"Q2.D", "Q4.D", "J2.1"}
	if e.verifyWithKiCad(path, d) == nil {
		t.Error("two swapped motor pins went unnoticed")
	}
}
