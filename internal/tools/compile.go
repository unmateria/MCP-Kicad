package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"mcp-kicad/internal/compile"
	"mcp-kicad/internal/place2/gate"
	"mcp-kicad/internal/place2/metrics"
	"mcp-kicad/internal/place2/templates"
	"mcp-kicad/internal/place2/textplace"
	"mcp-kicad/internal/sexp"
)

// CompileResult is the outcome of compiling one .design.json source.
type CompileResult struct {
	SchematicPath string
	PNGPath       string
	Report        string
	NetDefects    []NetDefect // non-empty means the emitted netlist != the declared one
}

// buildSchematic runs the geometry pipeline: everything that turns a parsed
// design into a finished schematic IN MEMORY — placement, wiring, the gate,
// solder dots, text placement — and nothing that touches the disk.
func (e *Env) buildSchematic(d *compile.Design) (*sexp.Schematic, string, []NetDefect, error) {
	sg, err := e.newLibGeom()
	if err != nil {
		return nil, "", nil, err
	}
	layout, err := compile.Resolve(d, sg, tmplGeom{})
	if err != nil {
		return nil, "", nil, err
	}

	sch, err := newEmptySchematic()
	if err != nil {
		return nil, "", nil, err
	}
	if d.Sheet == "A3" {
		sch.SetPaper("A3")
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "compile %s: %d blocks\n", d.Project, len(layout.Blocks))

	blockByName := make(map[string]compile.Block, len(d.Blocks))
	for _, blk := range d.Blocks {
		blockByName[blk.Name] = blk
	}

	for _, pb := range layout.Blocks {
		blk := blockByName[pb.Name]
		if blk.Template != "" {
			tpl, err := templates.Get(blk.Template)
			if err != nil {
				return nil, "", nil, fmt.Errorf("block %s: %w", pb.Name, err)
			}
			pinMap := map[string]string{}
			for _, ep := range tpl.ExternalPins {
				if net, ok := blk.Connect[ep.Label]; ok {
					pinMap[ep.From] = net
				}
			}
			res, err := templates.Stamp(sch, tpl, templates.StampOptions{
				Anchor:    [2]float64{pb.OriginX, pb.OriginY},
				RefMap:    blk.Refs,
				PinMap:    pinMap,
				EmbedFunc: func(libID string) error { return e.embedLibSymbol(sch, libID) },
				PowerLibFor: func(net string) string {
					if lib, ok := d.PowerNets[net]; ok {
						return lib
					}
					return netNameToPowerLibID(net)
				},
			})
			if err != nil {
				return nil, "", nil, fmt.Errorf("block %s: stamp %s: %w", pb.Name, blk.Template, err)
			}
			fmt.Fprintf(&sb, "  block %-8s template %s: %d symbols, %d wires\n",
				pb.Name, blk.Template, len(res.PlacedRefs), res.WiresAdded)
		} else {
			for _, ps := range pb.Symbols {
				if err := e.embedLibSymbol(sch, ps.LibID); err != nil {
					return nil, "", nil, fmt.Errorf("block %s: %s: %w", pb.Name, ps.Ref, err)
				}
				unit := ps.Unit
				if unit < 1 {
					unit = 1
				}
				pinNums := extractPinNumbers(sch, ps.LibID, unit)
				libDef := sch.FindLibDef(ps.LibID)
				inst := sexp.NewSymbolInstance(ps.LibID, ps.Ref, ps.Value, "",
					ps.X, ps.Y, float64(ps.Rot), unit, pinNums, sch.UUID(), true, true, libDef)
				if ps.Mirror {
					sexp.SetSymbolMirror(inst, "y")
				}
				sch.AddSymbol(inst)
				sexp.FixLabelPositions(sch, ps.Ref)
			}
			fmt.Fprintf(&sb, "  block %-8s %d symbols\n", pb.Name, len(pb.Symbols))
		}
	}

	if note := checkHasTerminals(d); note != "" {
		fmt.Fprint(&sb, note)
	}

	if err := checkPowerRails(d); err != nil {
		return nil, "", nil, err
	}

	if err := checkPinContacts(sch, d); err != nil {
		return nil, "", nil, err
	}

	if err := e.draft(sch, d, &sb); err != nil {
		return nil, "", nil, err
	}

	// The drawing never breaks a geometric rule, so this never takes anything
	// away; it stays because what it would let through is a short nobody can see.
	gateResult := gate.Enforce(sch)
	fmt.Fprintf(&sb, "%s\n", gateResult.String())

	// Solder dots, once the wire geometry is final — after the gate has
	// removed wires and the welder has added them, so the dots describe what
	// is actually drawn. This is what tells a reader that a wire running
	// through a pin is CONNECTED to it rather than passing over it; without
	// it the netlist can be perfect and the drawing still unreadable. Two
	// experienced readers looked at this compiler's output and concluded that
	// almost nothing in it was joined — right about the drawing, wrong about
	// the netlist. VerifyNetlist below guarantees a dot never merged two nets.
	if added := sexp.EnsureJunctions(sch); added > 0 {
		fmt.Fprintf(&sb, "junctions: %d solder dot(s) added\n", added)
	}

	autoNC := e.applyNoConnects(sch, d, &sb)
	if len(autoNC) > 0 {
		fmt.Fprintf(&sb, "auto no_connect (%d pins): %s\n", len(autoNC), strings.Join(autoNC, " "))
	}

	if note := fitToSheet(sch); note != "" {
		fmt.Fprintf(&sb, "sheet: %s\n", note)
	}

	// The compiler's post-condition, checked on the finished schematic: what
	// we emitted implements exactly the netlist the source declared. The
	// geometric gate cannot stand in for this — a wire landing on a foreign
	// pin makes two nets one, which is geometrically consistent and silent.
	// A gate demotion deletes the wires of the net it demotes, which can strip
	// a power symbol of its stub and leave it floating. Sweep those away before
	// verifying: they connect nothing and KiCad counts each as an error.
	if n := dropOrphanPowerSymbols(sch); n > 0 {
		fmt.Fprintf(&sb, "power: removed %d symbol(s) stranded by a gate demotion (their pins carry labels now)\n", n)
	}

	if flush := flushPowerPairs(sch); len(flush) > 0 {
		fmt.Fprintf(&sb, "power symbols drawn flush (different rails, reads as connected): %s — add cells between those parts\n",
			strings.Join(flush, "; "))
	}

	// Counted on the FINISHED sheet, which means after dropOrphanPowerSymbols
	// as well as after the labels that were in the way are gone. Counting it
	// where it used to sit — before those symbols are removed — reported 47
	// collisions for a file that has 42, so the number the author iterated
	// against was not the number the drawing had.
	if cols := textplace.Collisions(sch); len(cols) > 0 {
		total, fixable := 0.0, 0
		for _, c := range cols {
			total += c.Area
			if !c.Intrinsic {
				fixable++
			}
		}
		// Split the count. On a 27-symbol board, 33 of 41 collisions were
		// inside their own packages; one number sent the author hunting all
		// of them when only eight were worth an iteration.
		note := ""
		if fixable < len(cols) {
			note = fmt.Sprintf(" — %d worth chasing, %d intrinsic to their own symbols", fixable, len(cols)-fixable)
		}
		fmt.Fprintf(&sb, "text: %d residual collision(s), %.1f mm2%s\n      worst: %s\n",
			len(cols), total, note, cols[0])
	} else {
		// Explicit, so the author never has to deduce the zero from a
		// missing line.
		fmt.Fprintf(&sb, "text: 0 collisions\n")
	}

	defects := VerifyNetlist(sch, d)
	switch {
	case len(d.Nets) == 0:
		fmt.Fprintf(&sb, "netlist: nothing to verify — the source declares no nets\n")
	case len(defects) == 0:
		fmt.Fprintf(&sb, "netlist: verified — %d declared nets implemented exactly\n", len(d.Nets))
	default:
		fmt.Fprintf(&sb, "netlist: FAILED — %d defect(s)\n", len(defects))
		for _, def := range defects {
			fmt.Fprintf(&sb, "  %s\n", def)
		}
	}

	return sch, sb.String(), defects, nil
}

// CompileDesign compiles a .design.json source into a complete schematic:
// parse → resolve placement → stamp templates + emit symbols → draw → gate →
// no_connect → sheet fit → footprints → KiCad's ERC and netlist → render.
// outSchPath == "" defaults to <design dir>/<project>.kicad_sch.
func (e *Env) CompileDesign(designPath, outSchPath string) (*CompileResult, error) {
	d, err := compile.ParseDesignFile(designPath)
	if err != nil {
		return nil, err
	}
	if outSchPath == "" {
		outSchPath = filepath.Join(filepath.Dir(designPath), d.Project+".kicad_sch")
	}
	absOut, err := filepath.Abs(outSchPath)
	if err != nil {
		return nil, err
	}

	sch, report, defects, err := e.buildSchematic(d)
	if err != nil {
		return nil, err
	}
	fpNote, err := e.assignFootprints(sch, d)
	if err != nil {
		return nil, err
	}

	sb := strings.Builder{}
	sb.WriteString(report)
	sb.WriteString(fpNote)

	if err := os.MkdirAll(filepath.Dir(absOut), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(absOut, []byte(sch.Serialize()), 0o644); err != nil {
		return nil, err
	}
	if wrote, err := ensureProjectFile(absOut); err != nil {
		fmt.Fprintf(&sb, "project file not written: %v\n", err)
	} else if wrote {
		fmt.Fprintf(&sb, "project: wrote %s — open it in KiCad, then Tools > Update PCB from Schematic (F8)\n",
			strings.TrimSuffix(filepath.Base(absOut), ".kicad_sch")+".kicad_pro")
	}

	m := metrics.Compute(sch)
	fmt.Fprintf(&sb, "\nmetrics:\n%s", m.String())

	// Three independent readings of the same finished file. KiCad creates the
	// project's lock file empty and fills it a moment later; a second kicad-cli
	// opening the project in between reports an error the schematic does not
	// have. So they take turns, and only the rasterising runs beside the ERC.
	var erc, pngPath, renderNote string
	var kicadErr error
	if e.KicadCLI != "" {
		kicadErr = e.verifyWithKiCad(absOut, d)
		svgPath, renderErr := exportSchematicSVG(absOut, e.KicadCLI, filepath.Dir(absOut))
		var wg sync.WaitGroup
		wg.Add(1)
		go func() { defer wg.Done(); erc = e.AutoValidateSCH(absOut) }()
		if renderErr == nil {
			var png []byte
			if png, renderErr = rasterizeSchematic(svgPath); renderErr == nil {
				pngPath = strings.TrimSuffix(absOut, ".kicad_sch") + ".png"
				renderErr = os.WriteFile(pngPath, png, 0o644)
			}
		}
		if renderErr != nil {
			pngPath, renderNote = "", fmt.Sprintf("render skipped: %v\n", renderErr)
		}
		wg.Wait()
		if kicadErr == nil {
			fmt.Fprintf(&sb, "\nKiCad netlist: verified — KiCad reads the %d declared nets exactly as declared\n", len(d.Nets))
		} else {
			fmt.Fprintf(&sb, "\nKiCad netlist: FAILED — %v\n", kicadErr)
		}
	}
	if erc != "" {
		fmt.Fprintf(&sb, "\nERC:\n%s\n", erc)
	}
	sb.WriteString(renderNote)

	res := &CompileResult{SchematicPath: absOut, PNGPath: pngPath, Report: sb.String(), NetDefects: defects}
	if len(defects) > 0 {
		// The result is returned ALONGSIDE the error: the schematic and its
		// preview are on disk and the report explains what happened, which is
		// what diagnosing needs. But a caller that only checks err must never
		// be handed a schematic whose netlist we already know is wrong.
		return res, fmt.Errorf("emitted netlist does not match the declared one (%d defect(s); see report)", len(defects))
	}
	if kicadErr != nil {
		return res, fmt.Errorf("KiCad does not read the declared netlist: %w", kicadErr)
	}
	return res, nil
}

// applyNoConnects places explicit no_connect markers plus, for references
// declared "unused", one marker on every pin left untouched by nets, wires,
// labels and power symbols. Returns the auto-marked pin list for the report.
func (e *Env) applyNoConnects(sch *sexp.Schematic, d *compile.Design, sb *strings.Builder) []string {
	// Report the explicit ones too. They used to be applied in silence, so the
	// only way to confirm a no_connect had landed was to hunt for the X in the
	// PNG — which is exactly what one session ended up doing.
	var explicit []string
	for _, refPin := range d.NoConnect.Pins {
		if x, y, ok := sexp.FindPinPosition(sch, refPin); ok {
			sch.AddNoConnect(sexp.NewNoConnect(x, y))
			explicit = append(explicit, refPin)
		} else {
			fmt.Fprintf(sb, "no_connect: pin %s not found\n", refPin)
		}
	}
	if len(explicit) > 0 {
		fmt.Fprintf(sb, "no_connect (%d declared): %s\n", len(explicit), strings.Join(explicit, " "))
	}
	var auto []string
	if len(d.NoConnect.Unused) == 0 {
		return auto
	}
	unused := map[string]bool{}
	for _, ref := range d.NoConnect.Unused {
		unused[ref] = true
	}
	connSet := sexp.ConnectedPins(sch)
	ncSet := sexp.NoConnectPointSet(sch)
	for _, sym := range sexp.ReadSymbols(sch) {
		if !unused[sym.Reference] {
			continue
		}
		for _, pin := range sym.Pins {
			key := [2]float64{sexp.Round2(pin.X), sexp.Round2(pin.Y)}
			if connSet[key] || ncSet[key] {
				continue
			}
			sch.AddNoConnect(sexp.NewNoConnect(pin.X, pin.Y))
			ncSet[key] = true
			auto = append(auto, sym.Reference+"."+pin.Number)
		}
	}
	return auto
}

// CompileSchematicArgs is the MCP input for compile_schematic.
type CompileSchematicArgs struct {
	Design     string `json:"design,omitempty"      jsonschema:"The .design.json source ITSELF as JSON text. Use this when you have no way to write files (e.g. Claude Desktop): the source is saved next to the output so it can be edited and recompiled. Either this or design_path."`
	DesignPath string `json:"design_path,omitempty" jsonschema:"Path to an existing .design.json declarative source (see docs/compiler/FORMAT.md). Either this or design."`
	OutputPath string `json:"output_path,omitempty" jsonschema:"Optional output .kicad_sch path; default <design dir>/<project>.kicad_sch"`
}

func (e *Env) handleCompileSchematic(_ context.Context, _ *mcp.CallToolRequest, input CompileSchematicArgs) (res *mcp.CallToolResult, _ any, _ error) {
	defer recoverToolPanic(&res)

	designPath := input.DesignPath
	savedNote := ""

	// Inline source. Without this the declarative path is unusable from any
	// client that has no filesystem — which is most of them — and the caller
	// falls back to the low-level tools, which skip the whole quality
	// pipeline (no text placement, no weld, no netlist verification).
	if strings.TrimSpace(input.Design) != "" {
		if designPath != "" {
			return toolText("error: pass either design (the source itself) or design_path, not both"), nil, nil
		}
		d, err := compile.ParseDesign([]byte(input.Design))
		if err != nil {
			// Show the shape, not just the complaint. A caller who cannot read
			// the repo has no other way to see what was expected, and guessing
			// it from successive rejections is how the first real session went.
			return toolText(fmt.Sprintf(`error: the inline design source is not valid: %v

Expected shape (call design_guide for the full format and a worked example):

{
  "version": 1,
  "project": "my_circuit",
  "blocks": [
    { "name": "main", "symbols": [
        { "ref": "R1", "lib": "Device:R", "value": "10k" },
        { "ref": "D1", "lib": "Device:LED", "value": "RED",
          "place": { "pin": "A", "at": "R1.2", "dir": "right", "cells": 3 } }
    ]}
  ],
  "nets": { "OUT": ["R1.2", "D1.A"] },
  "power_nets": { "GND": "power:GND" }
}

Most common mistakes: omitting "version", writing "components" instead of
"symbols", making "nets" an array instead of a map, and giving x/y instead of
a "place" anchor.`, err)), nil, nil
		}
		project := d.Project
		if project == "" {
			project = "design"
		}
		dir := filepath.Join(e.OutputDir, project)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return toolText(fmt.Sprintf("error: cannot create %s: %v", dir, err)), nil, nil
		}
		designPath = filepath.Join(dir, project+".design.json")
		if err := os.WriteFile(designPath, []byte(input.Design), 0o644); err != nil {
			return toolText(fmt.Sprintf("error: cannot save the source: %v", err)), nil, nil
		}
		savedNote = "\nsource saved: " + designPath + "  (edit this and recompile — never the .kicad_sch)"
	}

	if designPath == "" {
		return toolText("error: provide design (the source itself) or design_path"), nil, nil
	}

	out, err := e.CompileDesign(designPath, input.OutputPath)
	if err != nil && out == nil {
		return toolText(fmt.Sprintf("compile error: %v%s", err, savedNote)), nil, nil
	}
	report := out.Report + "\nschematic: " + out.SchematicPath + savedNote
	if err != nil {
		// Netlist defects come with a usable result: show the report and the
		// preview, which is what the fix is worked out from, but lead with
		// the failure so it cannot be mistaken for a good build.
		report = fmt.Sprintf("COMPILE FAILED: %v\n\n%s", err, report)
	}
	return e.withInlinePNG(toolText(report), out.SchematicPath), nil, nil
}

// RegisterCompileTools registers the design-compiler tool set.
func RegisterCompileTools(s *mcp.Server, env *Env) {
	mcp.AddTool(s, &mcp.Tool{
		Name: "compile_schematic",
		Description: "THE way to build a schematic. Pass the whole design as one declarative source — either inline in `design` (no files needed) or as `design_path` — and get back a complete .kicad_sch with placement, wiring, power symbols, no_connects, ERC and a rendered preview. " +
			"Prefer this over add_symbol/connect_pins/connect_netlist for anything you are creating: those are single-step editors that DO NOT run text placement, wire welding or netlist verification, so schematics built with them come out with overlapping text and can carry undetected shorts. " +
			"Read design_guide FIRST. To change anything, edit the source and recompile — never the .kicad_sch.",
	}, WrapTool(env.Log, "compile_schematic", env.handleCompileSchematic))
	mcp.AddTool(s, &mcp.Tool{
		Name:        "design_guide",
		Description: "Read-only, and the FIRST thing to call before writing a design: a complete worked example you can copy, the full .design.json syntax (what the fields are called and how nets and placement are expressed), and the human-schematic conventions — signal flow, power rails, decoupling spacing in grid cells, wire-vs-label criteria, and the iteration protocol.",
	}, WrapTool(env.Log, "design_guide", env.handleDesignGuide))
}
