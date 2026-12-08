"""Add the macOS presentation probe to an isolated native test build."""

from pathlib import Path


def add_presentation_probe(mygo_dir: Path, overlay_dir: Path, mapping: dict[str, str]) -> None:
    """Instrument the copied SDK, leaving its source and the module cache intact."""
    metal = mygo_dir / "internal/gpu/metal"
    patches = {
        metal / "metal.go": (
            ('\t\tr.redrew = redrewNothing\n\t\treturn nil',
             '\t\tr.redrew = redrewNothing\n\t\ttraceAnimationUnchanged(r.layer)\n\t\treturn nil'),
            ('\t\tsend(drawable, "present")',
             '\t\ttraceAnimationPresent(r.layer, drawable, s.AnimationPerfMarkers)\n\t\tsend(drawable, "present")'),
            ('\t\tsend(cb, "presentDrawable:", drawable)',
             '\t\ttraceAnimationPresent(r.layer, drawable, s.AnimationPerfMarkers)\n\t\tsend(cb, "presentDrawable:", drawable)'),
        ),
        metal / "present.go": (
            ('r.pending.size.Width, r.pending.size.Height, r.pending.size.Clear = s.Width, s.Height, s.Clear',
             'r.pending.size.Width, r.pending.size.Height, r.pending.size.Clear = s.Width, s.Height, s.Clear\n'
             '\tr.pending.size.AnimationPerfMarkers = append([]string(nil), s.AnimationPerfMarkers...)'),
            ('\tsend(p.cb, "presentDrawable:", drawable)',
             '\ttraceAnimationPresent(r.layer, drawable, p.size.AnimationPerfMarkers)\n\tsend(p.cb, "presentDrawable:", drawable)'),
        ),
        mygo_dir / "internal/scene/scene.go": (
            ("type Scene struct {", "type Scene struct {\n\tAnimationPerfMarkers []string"),
            ("s.Width, s.Height, s.Clear = width, height, color",
             "s.Width, s.Height, s.Clear = width, height, color\n"
             "\tclear(s.AnimationPerfMarkers)\n\ts.AnimationPerfMarkers = s.AnimationPerfMarkers[:0]"),
        ),
        mygo_dir / "ui/paint.go": (
            ("// Now returns the time of the frame being painted, which drawings that",
             "// MarkAnimationPerfFrame records visible content in this scene.\n"
             "func (p *Painter) MarkAnimationPerfFrame(r Rect, name string) {\n"
             "\tmarkers := &p.rt.scene.AnimationPerfMarkers\n"
             "\tif p.opacity > 0 && p.visible(r, 0) && !slices.Contains(*markers, name) {\n"
             "\t\t*markers = append(*markers, name)\n"
             "\t}\n}\n\n// Now returns the time of the frame being painted, which drawings that"),
        ),
        mygo_dir / "backend_darwin.go": (
            ('\t"github.com/egoist/mygo/internal/darwin"',
             '\t"github.com/egoist/mygo/internal/darwin"\n\t"github.com/egoist/mygo/internal/gpu/metal"'),
            ('func newBackend() platform.Backend',
             'func init() { App.OnQuit(metal.FlushAnimationProbe) }\n\n'
             'func AnimationPerfClock() float64 { return metal.AnimationPerfClock() }\n\n'
             'func newBackend() platform.Backend'),
        ),
    }

    for source, replacements in patches.items():
        code = source.read_text()
        for before, after in replacements:
            if code.count(before) != 1:
                raise RuntimeError(f"the MyGo presentation probe no longer matches {source.name}")
            code = code.replace(before, after, 1)
        target = overlay_dir / f"animation-{source.name}"
        target.write_text(code)
        mapping[str(source)] = str(target)

    templates = Path(__file__).resolve().parents[2] / "test/e2e/ssh-integration"
    mapping[str(metal / "zz_animation_probe_darwin.go")] = str(templates / "animation-present.go.in")
    mapping[str(mygo_dir / "zz_animation_activity_darwin.go")] = str(templates / "animation-activity.go.in")
