package transfer

import (
	"context"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

type Locks struct {
	mu      sync.Mutex
	held    map[*transferLock]struct{}
	changed chan struct{}
}

type transferLock struct {
	key, path string
	directory bool
	owner     *Job
}

func (l *Locks) acquire(ctx context.Context, key, name string, directory bool, owner *Job) (func(), error) {
	if key == "local" {
		// Serialize aliases conservatively; actual filesystem paths and conflict
		// decisions retain their original spelling. Exclusive rename seals the
		// remaining race with processes outside this queue.
		name = localPathKey(name)
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		l.mu.Lock()
		if l.changed == nil {
			l.changed = make(chan struct{})
			l.held = map[*transferLock]struct{}{}
		}
		blocked := false
		for existing := range l.held {
			if existing.owner == owner || existing.key != key {
				continue
			}
			if existing.path == name || (existing.directory && transferWithin(existing.path, name)) ||
				(directory && transferWithin(name, existing.path)) {
				blocked = true
				break
			}
		}
		if !blocked {
			lock := &transferLock{key, name, directory, owner}
			l.held[lock] = struct{}{}
			l.mu.Unlock()
			return sync.OnceFunc(func() {
				l.mu.Lock()
				delete(l.held, lock)
				close(l.changed)
				l.changed = make(chan struct{})
				l.mu.Unlock()
			}), nil
		}
		changed := l.changed
		l.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func localPathKey(name string) string {
	return norm.NFC.String(cases.Fold().String(norm.NFC.String(filepath.ToSlash(resolveLocalLockPath(name)))))
}

// resolveLocalLockPath resolves existing ancestor symlinks without following a
// leaf symlink so local lock keys match across symlinked parent directories.
func resolveLocalLockPath(name string) string {
	clean := filepath.Clean(name)
	cur := filepath.Dir(clean)
	if cur == clean {
		if resolved, err := filepath.EvalSymlinks(clean); err == nil {
			return resolved
		}
		return clean
	}
	tail := []string{filepath.Base(clean)}
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := make([]string, 0, 1+len(tail))
			parts = append(parts, resolved)
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Join(parts...)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func transferWithin(parent, child string) bool {
	return strings.HasPrefix(child, strings.TrimSuffix(parent, "/")+"/")
}
