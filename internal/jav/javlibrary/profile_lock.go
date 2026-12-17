package javlibrary

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"
)

// profileLocks serialises launches that share a profile directory inside this
// process. Cross-process collisions surface as the browser exiting during
// startup, which the connect loop reports with a clear message.
var profileLocks sync.Map

// acquireProfileLock reserves a profile directory for one browser launch and
// returns the release function. It waits until timeout so a queue of sweeps
// runs one after another instead of fighting over the same profile.
func acquireProfileLock(ctx context.Context, profile string, timeout time.Duration) (func(), error) {
	if profile == "" {
		return func() {}, nil
	}
	key := filepath.Clean(profile)
	value, _ := profileLocks.LoadOrStore(key, &sync.Mutex{})
	mutex := value.(*sync.Mutex)

	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	acquired := make(chan struct{})
	go func() {
		mutex.Lock()
		close(acquired)
	}()

	select {
	case <-acquired:
		return func() {
			mutex.Unlock()
			// Drop the entry so an idle process does not pin the map forever.
			profileLocks.Delete(key)
		}, nil
	case <-time.After(timeout):
		return nil, fmt.Errorf("javlibrary: profile %s is already in use by another sweep", profile)
	case <-ctx.Done():
		return nil, errors.Join(errors.New("javlibrary: profile lock wait canceled"), ctx.Err())
	}
}
