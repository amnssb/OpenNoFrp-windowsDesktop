//go:build !windows

package platform

import "sync"

type noopTray struct {
	mu        sync.Mutex
	started   bool
	callbacks TrayCallbacks
	state     TrayState
}

// NewTrayController returns a thread-safe no-op TrayController on non-Windows platforms.
func NewTrayController() TrayController {
	return &noopTray{}
}

func (t *noopTray) Start(cb TrayCallbacks) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.started = true
	t.callbacks = cb
	return nil
}

func (t *noopTray) Update(state TrayState) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.state = state
}

func (t *noopTray) Stop() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.started = false
	t.callbacks = TrayCallbacks{}
}
