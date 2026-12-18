package pluginrpc

import "sync"

// Process exit releases an unused mapping (including failed handshakes).
// Once Receive starts it takes sole ownership until the last copy finishes.
type frameReader struct {
	mu     sync.Mutex
	pixels []byte
	unmap  func([]byte) error
}

func (f *frameReader) take() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	b := f.pixels
	f.pixels = nil
	return b
}

func (f *frameReader) close() {
	if b := f.take(); b != nil {
		_ = f.unmap(b)
	}
}
