package vt

import (
	"bytes"
	"fmt"
	"testing"
)

func BenchmarkGridFrameReadRowCells(b *testing.B) {
	const cols, rows = 120, 40

	buildPayload := func(styled bool) []byte {
		var buf bytes.Buffer
		buf.WriteString("\x1b[H")
		for r := range rows {
			if styled {
				for c := range cols {
					fg := 16 + (r*cols+c)%216
					if c%4 == 0 {
						fmt.Fprintf(&buf, "\x1b[1;38;5;%dm%c", fg, 'A'+(r+c)%26)
					} else {
						fmt.Fprintf(&buf, "\x1b[0;38;5;%dm%c", fg, 'a'+(r+c)%26)
					}
				}
			} else {
				for c := range cols {
					buf.WriteByte(byte('a' + (r+c)%26))
				}
			}
			if r+1 < rows {
				buf.WriteString("\r\n")
			}
		}
		buf.WriteString("\x1b[0m")
		return buf.Bytes()
	}

	for _, tc := range []struct {
		name   string
		styled bool
	}{
		{"PlainASCII_120x40", false},
		{"Color256_120x40", true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			g, err := newGrid(cols, rows)
			if err != nil {
				b.Fatalf("newGrid: %v", err)
			}
			defer g.close()

			payload := buildPayload(tc.styled)
			g.write(payload)
			layout := Layout{Columns: cols, Rows: rows, CellWidth: 8, LineHeight: 16}

			// Warm up once before timing.
			f, err := g.frame(layout, 2, frame{}, false)
			if err != nil || len(f.rows) != rows {
				b.Fatalf("warmup frame: rows=%d err=%v", len(f.rows), err)
			}

			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				// Pass an empty previous frame so every row exercises readRowCells.
				f, err = g.frame(layout, 2, frame{}, false)
				if err != nil {
					b.Fatalf("frame: %v", err)
				}
			}
		})
	}
}
