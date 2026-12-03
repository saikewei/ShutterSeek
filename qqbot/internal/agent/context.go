package agent

import (
	"context"
	"sync"
)

type collectorKey struct{}

// DeliveryCollector records photo IDs selected by the deliver_photos tool during
// a single agent run, deduplicating and capping at maxPhotos.
type DeliveryCollector struct {
	mu   sync.Mutex
	max  int
	ids  []int64
	seen map[int64]bool
}

// NewDeliveryCollector creates a collector capped at maxPhotos items.
func NewDeliveryCollector(maxPhotos int) *DeliveryCollector {
	if maxPhotos <= 0 {
		maxPhotos = 6
	}
	return &DeliveryCollector{
		max:  maxPhotos,
		seen: make(map[int64]bool),
	}
}

// Add appends valid positive photo IDs up to the configured cap and returns accepted IDs.
func (c *DeliveryCollector) Add(photoIDs []int64) []int64 {
	c.mu.Lock()
	defer c.mu.Unlock()

	added := make([]int64, 0, len(photoIDs))
	for _, id := range photoIDs {
		if id <= 0 || c.seen[id] {
			continue
		}
		if len(c.ids) >= c.max {
			break
		}
		c.seen[id] = true
		c.ids = append(c.ids, id)
		added = append(added, id)
	}
	return added
}

// PhotoIDs returns a copy of all queued photo IDs in selection order.
func (c *DeliveryCollector) PhotoIDs() []int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.ids) == 0 {
		return nil
	}
	out := make([]int64, len(c.ids))
	copy(out, c.ids)
	return out
}

// WithCollector stores collector in ctx.
func WithCollector(ctx context.Context, c *DeliveryCollector) context.Context {
	return context.WithValue(ctx, collectorKey{}, c)
}

// CollectorFromContext retrieves the active DeliveryCollector from ctx.
func CollectorFromContext(ctx context.Context) (*DeliveryCollector, bool) {
	if ctx == nil {
		return nil, false
	}
	c, ok := ctx.Value(collectorKey{}).(*DeliveryCollector)
	return c, ok && c != nil
}
