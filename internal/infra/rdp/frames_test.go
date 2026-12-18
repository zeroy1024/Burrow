package rdp

import (
	"image"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/remote"
)

func TestFrameBoundaries(t *testing.T) {
	for _, mode := range []string{"marker", "legacy", "slow sweep", "missing end", "close", "resize", "continuous"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a, b := net.Pipe()
				defer b.Close()
				img := image.NewRGBA(image.Rect(0, 0, 80, 80))
				frame := reply{state: active, width: 80, height: 80, pixels: &img.Pix[0]}
				snapshots := 0
				c := &Client{handle: 1, raw: a, policy: remote.NewPolicy(nil), api: &library{
					free: func(uintptr) {}, call: func(_ uintptr, op uint32, _ *byte, _ uintptr, out *reply) int32 {
						if op != snapshot {
							t.Errorf("unexpected native operation %d", op)
						}
						snapshots++
						*out = frame
						return 0
					},
				}}
				defer c.Close()
				d := remote.NewDisplay(nil)
				submit := func(r reply) {
					t.Helper()
					c.mu.Lock()
					defer c.mu.Unlock()
					if err := c.output(d, r); err != nil {
						t.Fatal(err)
					}
				}
				marked := mode == "marker" || mode == "missing end"
				if marked {
					begin := frame
					begin.graphics = frameBegin
					submit(begin)
				}
				if mode == "slow sweep" {
					small := frame
					small.top, small.bottom, small.right = 20, 30, 12
					submit(small)
				}
				for y := 0; y < 80; y += 8 {
					strip := frame
					strip.right = 80
					strip.top, strip.bottom = uint32(y), uint32(y+8)
					img.Pix[img.PixOffset(0, y)] = 1
					submit(strip)
					if y < 72 {
						if mode == "slow sweep" && y%16 == 0 {
							time.Sleep(55 * time.Millisecond)
						} else {
							time.Sleep(2 * time.Millisecond)
						}
					}
					if d.Pending() {
						t.Fatalf("strip at %d exposed before frame", y)
					}
				}
				pointer := frame
				pointer.pointer = 2
				submit(pointer)
				if cur := d.Present(func(*image.RGBA) { t.Fatal("pointer exposed partial image") }); cur == nil || !cur.Hidden {
					t.Fatal("pointer blocked")
				}
				switch mode {
				case "marker":
					time.Sleep(60 * time.Millisecond)
					if d.Pending() {
						t.Fatal("flushed between markers")
					}
					end := frame
					end.graphics = frameEnd
					submit(end)
					if snapshots != 0 {
						t.Fatal("unnecessary snapshot")
					}
				case "legacy", "slow sweep":
					time.Sleep(3 * time.Millisecond)
				case "missing end":
					time.Sleep(155 * time.Millisecond)
				case "continuous":
					for range 12 {
						strip := frame
						strip.right = 80
						strip.bottom = 8
						submit(strip)
						time.Sleep(2 * time.Millisecond)
						if d.Pending() {
							break
						}
					}
				case "close", "resize":
					if mode == "close" {
						c.Close()
					} else {
						submit(reply{state: receive})
					}
					time.Sleep(time.Second)
					if d.Pending() || snapshots != 0 {
						t.Fatal("stale frame")
					}
					return
				}
				synctest.Wait()
				if !d.Pending() {
					t.Fatal("lost last update")
				}
				d.Present(func(p *image.RGBA) {
					for y := 0; y < 80; y += 8 {
						if p.RGBAAt(0, y).R != 1 {
							t.Fatalf("missing strip %d", y)
						}
					}
				})
				time.Sleep(time.Second)
				synctest.Wait()
				if d.Pending() || snapshots > 1 {
					t.Fatal("duplicate frame")
				}
			})
		})
	}
}

func TestReactivationReplaysInterleavedUpdates(t *testing.T) {
	var received []byte
	c := &Client{handle: 1, state: receive, policy: remote.NewPolicy(nil)}
	c.api = &library{call: func(_ uintptr, op uint32, b *byte, _ uintptr, out *reply) int32 {
		if op != step || b == nil {
			t.Fatal("unexpected activation call")
		}
		if c.state == receive && *b == 3 {
			out.state, out.graphics = receive, frameDefer
		} else {
			out.state = active
			received = append(received, *b)
		}
		return 0
	}}
	d := remote.NewDisplay(nil)
	for _, code := range []byte{0, 3, 4, 7} {
		packet := []byte{code}
		if err := c.consume(packet, d); err != nil {
			t.Fatal(err)
		}
		packet[0] = 99
	}
	if string(received) != "\x07\x00\x03\x04" || len(c.deferred) != 0 || c.deferredBytes != 0 {
		t.Fatalf("unexpected activation order %v", received)
	}
	c.deferredBytes = 8 << 20
	if c.deferFrame([]byte{3}) == nil {
		t.Fatal("accepted over-budget update")
	}
}

func TestBlankCheckActivationLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := net.Pipe()
		defer b.Close()
		checks := 0
		c := &Client{raw: a, handle: 1, state: active, policy: remote.NewPolicy(nil), api: &library{
			free: func(uintptr) {},
			call: func(_ uintptr, op uint32, packet *byte, _ uintptr, out *reply) int32 {
				switch op {
				case redrawBlank:
					checks++
				case step:
					out.state = uint32(*packet)
					out.capabilities = 4
				default:
					t.Errorf("unexpected operation %d", op)
				}
				return 0
			},
		}}
		d := remote.NewDisplay(nil)
		transition := func(state uint32) {
			t.Helper()
			if err := c.consume([]byte{byte(state), 0}, d); err != nil {
				t.Fatal(err)
			}
		}
		wait := func(duration time.Duration, want int) {
			t.Helper()
			time.Sleep(duration)
			synctest.Wait()
			if checks != want {
				t.Fatalf("blank checks %d, want %d", checks, want)
			}
		}
		c.armDisplayCheck() // No support advertised.
		wait(3*time.Second, 0)
		c.capabilities = 4
		c.armDisplayCheck()
		wait(time.Second, 0)
		transition(active) // Activity must not push the check back.
		wait(time.Second, 1)
		wait(5*time.Second, 1)
		transition(receive)
		transition(active)
		wait(time.Second, 1)
		transition(receive)
		wait(3*time.Second, 1)
		transition(active)
		wait(2*time.Second, 2)
		transition(receive)
		transition(active)
		c.Close()
		wait(3*time.Second, 2)
	})
}

func TestDesktopAfterLogon(t *testing.T) {
	for _, tc := range []struct {
		name          string
		paint, manual bool
		want          uint32
	}{
		{"stalled", false, false, redrawDesktop},
		{"desktop arrived", true, false, redrawBlank},
		{"manual refresh", false, true, redrawDesktop},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a, b := net.Pipe()
				defer b.Close()
				var ops []uint32
				img := image.NewRGBA(image.Rect(0, 0, 80, 80))
				img.Pix[0] = 1 // Non-black welcome screen
				c := &Client{state: active, capabilities: 12, handle: 1, raw: a, policy: remote.NewPolicy(nil), api: &library{
					free: func(uintptr) {},
					call: func(_ uintptr, op uint32, _ *byte, _ uintptr, out *reply) int32 {
						ops = append(ops, op)
						return 0
					},
				}}
				c.canRefresh.Store(true)
				defer c.Close()
				d := remote.NewDisplay(nil)
				event := func(flags uint32, paint bool) {
					t.Helper()
					c.mu.Lock()
					defer c.mu.Unlock()
					r := reply{state: active, width: 80, height: 80, pixels: &img.Pix[0], graphics: flags}
					if paint {
						r.right = 80
						r.bottom = 80
					}
					if err := c.output(d, r); err != nil {
						t.Fatal(err)
					}
				}
				event(0, true)
				event(frameLogonComplete, false)
				time.Sleep(time.Second)
				event(0, tc.paint)
				if tc.manual {
					if err := c.Send(t.Context(), remote.Input{Kind: remote.Refresh}); err != nil {
						t.Fatal(err)
					}
				}
				event(frameLogonComplete, false)
				time.Sleep(time.Second)
				synctest.Wait()
				if len(ops) != 1 || ops[0] != tc.want {
					t.Fatal(ops)
				}
				if d.AwaitingDesktop() == tc.paint {
					t.Fatal("wrong login wait state")
				}
				event(0, true)
				if d.AwaitingDesktop() {
					t.Fatal("late graphics ignored")
				}
				time.Sleep(4 * time.Second)
				synctest.Wait()
				if len(ops) != 1 {
					t.Fatal("repeated requests", ops)
				}
			})
		})
	}
}
