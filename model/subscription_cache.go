package model

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const activeSubscriptionCacheSize = 1 << 20

type activeSubscriptionCacheEntry struct {
	userID  int
	expires time.Time
	hasSub  bool
}

var activeSubscriptionCache struct {
	entries [activeSubscriptionCacheSize]atomic.Pointer[activeSubscriptionCacheEntry]
	loads   [256]sync.Mutex
}

// HasActiveUserSubscriptionCached checks subscription eligibility for billing.
func HasActiveUserSubscriptionCached(userID int) (bool, error) {
	if userID <= 0 {
		return false, errors.New("invalid userId")
	}
	index := userID % activeSubscriptionCacheSize
	slot := &activeSubscriptionCache.entries[index]
	if entry := slot.Load(); entry != nil && entry.userID == userID && time.Now().Before(entry.expires) {
		return entry.hasSub, nil
	}

	// Coalesce misses and serialize publication with post-commit invalidation.
	lock := &activeSubscriptionCache.loads[index%len(activeSubscriptionCache.loads)]
	lock.Lock()
	defer lock.Unlock()
	now := time.Now()
	if entry := slot.Load(); entry != nil && entry.userID == userID && now.Before(entry.expires) {
		return entry.hasSub, nil
	}

	var endTimes []int64
	err := DB.Model(&UserSubscription{}).
		Where("user_id = ? AND status = ? AND end_time > ?", userID, "active", now.Unix()).
		Order("end_time DESC").Limit(1).Pluck("end_time", &endTimes).Error
	if err != nil {
		return false, err
	}

	seconds := common.SyncFrequency
	if seconds <= 0 {
		seconds = 60
	}
	// Anchor the TTL before the query so a slow read cannot extend stale data.
	expires := now.Add(time.Duration(min(seconds, 60)) * time.Second)
	hasSub := len(endTimes) > 0 && endTimes[0] > time.Now().Unix()
	if hasSub {
		end := time.Unix(endTimes[0], 0)
		if end.Before(expires) {
			expires = end
		}
	}
	slot.Store(&activeSubscriptionCacheEntry{userID: userID, expires: expires, hasSub: hasSub})
	return hasSub, nil
}

func invalidateActiveSubscriptionCache(userID int) {
	if userID <= 0 {
		return
	}
	index := userID % activeSubscriptionCacheSize
	lock := &activeSubscriptionCache.loads[index%len(activeSubscriptionCache.loads)]
	lock.Lock()
	defer lock.Unlock()
	slot := &activeSubscriptionCache.entries[index]
	if entry := slot.Load(); entry != nil && entry.userID == userID {
		slot.Store(nil)
	}
}
