package tools

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

const fakeCLIEnv = "MCP_KICAD_FAKE_CLI"

// TestMain lets this test binary stand in for kicad-cli.
func TestMain(m *testing.M) {
	if os.Getenv(fakeCLIEnv) != "" {
		os.Exit(fakeKicadCLI())
	}
	os.Exit(m.Run())
}

// fakeKicadCLI stays a moment in the schematic's folder, the way KiCad holds
// the project, and leaves a note if it meets another instance there.
func fakeKicadCLI() int {
	dir := filepath.Dir(os.Args[len(os.Args)-1])
	run, err := os.CreateTemp(dir, "run-*.note")
	if err != nil {
		return 1
	}
	run.Close()
	busy := filepath.Join(dir, "busy")
	if err := os.Mkdir(busy, 0o755); err != nil {
		_ = os.WriteFile(filepath.Join(dir, "overlap"), nil, 0o644)
		return 0
	}
	time.Sleep(300 * time.Millisecond)
	_ = os.Remove(busy)
	return 0
}

// Two kicad-cli on one project race for its lock file, and the loser reported
// a parse error that CompileDesign passed on as an [MCP BUG] in the schematic.
func TestCompileDesign_RunsOneKicadCLIAtATime(t *testing.T) {
	e := tidyEnv(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	e.KicadCLI = self
	t.Setenv(fakeCLIEnv, "1")

	dir := t.TempDir()
	// The fake exports nothing, so the netlist check is expected to fail.
	_, _ = e.CompileDesign(filepath.Join("..", "..", "docs", "compiler", "led_18650.design.json"), filepath.Join(dir, "led.kicad_sch"))

	if runs, _ := filepath.Glob(filepath.Join(dir, "run-*.note")); len(runs) != 3 {
		t.Fatalf("kicad-cli ran %d times, want 3 (netlist, SVG, ERC)", len(runs))
	}
	if _, err := os.Stat(filepath.Join(dir, "overlap")); err == nil {
		t.Fatal("two kicad-cli had the same project open at once")
	}
}
