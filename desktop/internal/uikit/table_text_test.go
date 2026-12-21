package uikit

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestTableNameKeepsGraphemesAndReusesBackdrop(t *testing.T) {
	font := ui.Font{Size: 14}
	text := "e\u0301👩‍💻测试👩‍💻e\u0301"
	labels := make(tableLabels)
	entry := labels.get(text, font, true)
	for w := float32(3); w <= 180; w++ {
		shown := entry.fit(text, font, w)
		backdrop := entry.layout(text, font)
		if want := MiddleText(text, w, font); shown != want || entry.layout(text, font) != backdrop {
			t.Fatalf("width %v got %q want %q", w, shown, want)
		}
		rest := strings.NewReplacer("e\u0301", "", "👩‍💻", "", "测", "", "试", "", "…", "").Replace(shown)
		if rest != "" {
			t.Fatalf("split grapheme at %v: %q", w, shown)
		}
		if measured, _ := backdrop.Size(); measured > w && shown != "…" {
			t.Fatalf("%q overflowed %v", shown, w)
		}
	}
	if got := entry.fit(text, font, 200); got != text {
		t.Fatalf("expanding did not restore %q", got)
	}
	for i := range 10000 {
		labels.get(fmt.Sprint(i), font, true)
	}
	if len(labels) > 192 {
		t.Fatal("table kept a directory of old layouts")
	}
}
