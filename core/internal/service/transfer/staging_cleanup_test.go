package transfer

import (
	"context"
	"errors"
	"io/fs"
	"testing"

	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
)

type cleanupCheckClient struct {
	fileclient.Client
	fileclient.PrivateStageDirectory
	result error
}

func (c cleanupCheckClient) CheckPrivateDirectory(context.Context, string, fileclient.StageDirectoryUse) error {
	return c.result
}

func TestCleanupRequiresConfirmedStageAbsence(t *testing.T) {
	for _, c := range []struct {
		name   string
		err    error
		absent bool
	}{
		{"missing prerequisite", fs.ErrNotExist, false},
		{"missing directory", fileclient.ErrStageAbsent, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			job := &Job{Root: &Node{StageDirectory: "/dir", Temporary: "/dir/content"}, Temporary: map[string]struct{}{"/dir": {}, "/dir/content": {}}}
			// Any Stat or Remove after either reply would use the nil embedded client.
			err := Cleanup(t.Context(), cleanupCheckClient{result: c.err}, job)
			if c.absent {
				if err != nil || len(job.Temporary) != 0 {
					t.Fatalf("confirmed absence: %v, %v", err, job.Temporary)
				}
			} else if !errors.Is(err, c.err) || len(job.Temporary) != 2 {
				t.Fatalf("failed prerequisite: %v, %v", err, job.Temporary)
			}
		})
	}
}
