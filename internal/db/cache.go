package db

import (
	"context"
	"sync"
	"time"
)

type memCacheEntry struct {
	data      []byte
	expiresAt time.Time
}

func (e memCacheEntry) expired(now time.Time) bool {
	return !e.expiresAt.IsZero() && !now.Before(e.expiresAt)
}

var (
	mc   = make(map[string]memCacheEntry)
	mcMu sync.RWMutex
)

// SetCacheEntry stores valueJSON under key for ttl.
//
// A non-positive ttl stores the value without an expiry, so it stays until
// DeleteCacheEntry removes it or the process exits. The slice is stored as
// given; the caller must not mutate it afterwards.
func SetCacheEntry(key string, valueJSON []byte, ttl time.Duration) {
	mcMu.Lock()
	defer mcMu.Unlock()
	var expiresAt time.Time
	if ttl > 0 {
		expiresAt = time.Now().Add(ttl)
	}
	mc[key] = memCacheEntry{data: valueJSON, expiresAt: expiresAt}
}

// GetCacheEntry returns the value stored under key, and whether it was found.
//
// An expired entry is reported as absent; StartCleanup removes it. The
// returned slice is shared with the cache, so callers must not mutate it.
func GetCacheEntry(key string) ([]byte, bool) {
	mcMu.RLock()
	e, ok := mc[key]
	mcMu.RUnlock()
	if !ok {
		return nil, false
	}
	if e.expired(time.Now()) {
		return nil, false
	}
	return e.data, true
}

// TakeCacheEntry atomically removes an entry and reports whether it was live.
func TakeCacheEntry(key string) bool {
	mcMu.Lock()
	defer mcMu.Unlock()
	entry, ok := mc[key]
	delete(mc, key)
	return ok && !entry.expired(time.Now())
}

// DeleteCacheEntry removes the value stored under key, if any.
func DeleteCacheEntry(key string) {
	mcMu.Lock()
	defer mcMu.Unlock()
	delete(mc, key)
}

// StartCleanup removes expired entries until ctx is cancelled. interval must
// be positive.
//
// Reads already ignore expired entries. Cleanup prevents them from
// accumulating in memory.
func StartCleanup(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			mcMu.Lock()
			now := time.Now()
			for k, e := range mc {
				if e.expired(now) {
					delete(mc, k)
				}
			}
			mcMu.Unlock()
		}
	}
}
