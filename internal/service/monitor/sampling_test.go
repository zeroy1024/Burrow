package monitor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/infra/hostinfo"
)

type processFrameRunner struct {
	read func(command string) []byte
}

func (r processFrameRunner) Exec(_ context.Context, command string) ([]byte, error) {
	return r.read(command), nil
}

func (processFrameRunner) Files(context.Context) (hostinfo.Files, error) {
	return nil, errors.ErrUnsupported
}

func TestLinuxProcessRatesRestartAfterGapDuringSample(t *testing.T) {
	for _, tc := range []struct {
		name        string
		refresh     bool
		wantNextTop bool
	}{
		{name: "gap during basic poll"},
		{name: "gap during detail refresh", refresh: true, wantNextTop: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Unix(100, 0)
			now := start
			var elapsed time.Duration
			var reads int
			runner := processFrameRunner{read: func(command string) []byte {
				now = now.Add(elapsed)
				reads++
				used, idle := reads*100, reads*300
				frame := fmt.Sprintf("__SSH_DESK_MONITOR_V2__\x00cpu\x00cpu %d 0 0 %d\ncpu0 %d 0 0 %d\n\x00", used, idle, used, idle)
				if strings.Contains(command, "/proc/[0-9]*") {
					fields := strings.Fields("S " + strings.Repeat("0 ", 19))
					fields[11], fields[19] = fmt.Sprint(reads*reads*10), "1"
					frame += "processes\x001\x00top\x00ok\x00p/7\x007 (fixture) " + strings.Join(fields, " ") + "\n\x00"
				}
				return []byte(frame)
			}}
			svc := New(Options{Now: func() time.Time { return now }})
			defer svc.Close()
			ctx, cancel := context.WithCancel(t.Context())
			target := &target{
				key: "linux", ctx: ctx, cancel: cancel, platform: hostinfo.Linux,
				sampleSem: make(chan struct{}, 1), supported: true,
				sampler: hostinfo.For(hostinfo.Linux).NewSampler(runner),
			}
			svc.targets[target.key] = target
			read := func(offset, duration time.Duration, fromPoll bool) *hostinfo.Metrics {
				t.Helper()
				now, elapsed = start.Add(offset), duration
				retry, err := svc.executeSample(ctx, target, fromPoll)
				if retry || err != nil {
					t.Fatalf("sample at %v returned retry %v, error %v", offset, retry, err)
				}
				snap, _ := svc.Snapshot(target.key)
				return snap.Metrics
			}

			read(0, 0, true)
			before := read(2*time.Second, 0, true)
			if len(before.Top) != 1 {
				t.Fatal("second poll did not publish the initial process rank")
			}
			gap := read(8200*time.Millisecond, time.Second, !tc.refresh)
			if len(gap.Top) != 0 || gap.CPU != nil {
				t.Fatalf("sample crossing the fresh window published stale rates: %+v", gap)
			}
			next := read(11200*time.Millisecond, 0, true)
			if next.CPU == nil || (len(next.Top) > 0) != tc.wantNextTop {
				t.Fatalf("unexpected first poll after gap: %+v", next)
			}
			recovered := read(13200*time.Millisecond, 0, true)
			if len(recovered.Top) != 1 || recovered.Top[0] == before.Top[0] {
				t.Fatalf("process rank did not recover from fresh counters: %+v", recovered)
			}
		})
	}
}
