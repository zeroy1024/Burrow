package fileclient

import (
	"encoding/binary"
	"testing"
)

func TestStageOwnershipMustBeReported(t *testing.T) {
	for _, c := range []struct {
		name  string
		words []uint32
		ok    bool
	}{
		{"root explicitly reported", []uint32{6, 0, 0, 0040700}, true},
		{"owner omitted", []uint32{4, 0040700}, false},
		{"permissions omitted", []uint32{2, 0, 0}, false},
		{"type omitted", []uint32{6, 1001, 1001, 0700}, false},
		{"unknown wire type", []uint32{6, 0, 0, 0o170600}, false},
		{"incomplete attributes", []uint32{6, 1001}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var packet []byte
			for _, word := range c.words {
				packet = binary.BigEndian.AppendUint32(packet, word)
			}
			attr, err := decodeStageAttrs(packet)
			if (err == nil) != c.ok {
				t.Fatalf("attrs %v, error %v", attr, err)
			}
		})
	}
}
