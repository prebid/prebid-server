package doohcreativeapproval

import (
	"encoding/binary"
	"fmt"
	"time"

	"github.com/coocood/freecache"
)

type cachedApprovalLookup struct {
	Status     approvalStatus
	RefreshDue bool
}

type approvalCache struct {
	cache *freecache.Cache
	now   func() time.Time
}

func newApprovalCache(sizeBytes int) *approvalCache {
	return &approvalCache{cache: freecache.NewCache(sizeBytes), now: time.Now}
}

// The in-process value is an eight-byte refresh deadline followed by the status.
// FreeCache retains the last decision past the deadline until it is evicted.
func (c *approvalCache) get(key string) (cachedApprovalLookup, bool) {
	data, err := c.cache.Get([]byte(key))
	if err != nil || len(data) <= 8 {
		return cachedApprovalLookup{}, false
	}
	status := approvalStatus(data[8:])
	if !isValidApprovalStatus(status) {
		return cachedApprovalLookup{}, false
	}
	refreshAt := int64(binary.BigEndian.Uint64(data))
	return cachedApprovalLookup{Status: status, RefreshDue: c.now().UnixNano() >= refreshAt}, true
}

func (c *approvalCache) set(key string, status approvalStatus, refreshSeconds int) error {
	if key == "" || refreshSeconds <= 0 || !isValidApprovalStatus(status) {
		return nil
	}
	refreshAt := c.now().Add(time.Duration(refreshSeconds) * time.Second).UnixNano()
	data := make([]byte, 8+len(status))
	binary.BigEndian.PutUint64(data, uint64(refreshAt))
	copy(data[8:], status)
	if err := c.cache.Set([]byte(key), data, 0); err != nil {
		return fmt.Errorf("store approval cache entry: %w", err)
	}
	return nil
}
