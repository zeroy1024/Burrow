package fileclient

import "testing"

func TestMLSDDistinguishesUnknownSizeFromEmptyFile(t *testing.T) {
	for _, test := range []struct {
		name, listing string
		wantSize      int64
	}{
		{name: "missing file size", listing: "type=file; data", wantSize: -1},
		{name: "empty file", listing: "type=file;size=0; data", wantSize: 0},
		{name: "directory without size", listing: "type=dir; data", wantSize: 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			entry, skip, err := parseMLSDEntry(test.listing)
			if err != nil || skip || entry.Size != test.wantSize {
				t.Fatalf("size = %d, skip = %v, error = %v", entry.Size, skip, err)
			}
		})
	}
}
