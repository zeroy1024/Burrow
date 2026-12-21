package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"testing"

	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
)

type settlingTransferClient struct {
	copyTestClient
	final string
	reads int
}

func (c *settlingTransferClient) OpenRead(ctx context.Context, name string, offset int64) (io.ReadCloser, error) {
	if c.reads == 0 {
		c.files[name] = []byte(c.final)
	}
	c.reads++
	return c.copyTestClient.OpenRead(ctx, name, offset)
}

func TestResumeRechecksGrowingUnconfirmedPart(t *testing.T) {
	for _, test := range []struct {
		name, final string
		wantErr     bool
	}{
		{name: "only the unconfirmed tail grew", final: "abcde"},
		{name: "the confirmed prefix changed", final: "xyzde", wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			const name = "/upload.part"
			target := &settlingTransferClient{
				copyTestClient: copyTestClient{files: map[string][]byte{name: []byte("abcd")}},
				final:          test.final,
			}
			digest := sha256.Sum256([]byte("abc"))
			node := &Node{
				Temporary:  name,
				Entry:      fileclient.Entry{Size: 6},
				Checkpoint: &Checkpoint{Offset: 3, Digest: hex.EncodeToString(digest[:])},
			}
			resume, err := prepareTransferResume(t.Context(), target, node)
			if test.wantErr {
				if err == nil || target.reads != 1 {
					t.Fatalf("changed prefix was retried or reused: reads=%d err=%v", target.reads, err)
				}
				return
			}
			if err != nil || resume.offset != 3 || target.reads != 2 || node.Partial == nil || node.Partial.Size != 5 {
				t.Fatalf("resume did not use the stable part: offset=%d reads=%d partial=%v err=%v", resume.offset, target.reads, node.Partial, err)
			}
		})
	}
}
