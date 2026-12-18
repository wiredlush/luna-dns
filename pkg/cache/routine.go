package cache

import (
	"context"
	"time"
)

func (c *Cache) Run(ctx context.Context) {
	ticker := time.NewTicker(max(time.Second, min(c.ttl, time.Minute)))
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.deleteOldEntries()
		}
	}
}

func (c *Cache) deleteOldEntries() int {
	now := c.now()
	count := 0
	for i := range c.shards {
		s := &c.shards[i]
		s.Lock()
		for _, elem := range s.entries {
			item := elem.Value.(*cacheEntry)
			if !now.Before(item.expires) && !item.retained(now, c.staleTTL) {
				s.remove(elem)
				count++
			}
		}
		s.Unlock()
	}
	return count
}
