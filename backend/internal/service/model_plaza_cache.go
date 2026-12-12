package service

import "sync/atomic"

// ModelPlazaCache is the process-local invalidation handle shared by the
// model-plaza handler and mutation services. It deliberately carries no data
// so callers cannot observe or mutate another user's cached response.
type ModelPlazaCache struct {
	onInvalidate atomic.Value // stores func()
}

// NewModelPlazaCache creates a cache invalidation handle.
func NewModelPlazaCache() *ModelPlazaCache {
	return &ModelPlazaCache{}
}

// SetOnInvalidate installs the handler-owned cache clear callback.
func (c *ModelPlazaCache) SetOnInvalidate(callback func()) {
	if c == nil || callback == nil {
		return
	}
	c.onInvalidate.Store(callback)
}

// Invalidate clears all cached plaza responses in this process.
func (c *ModelPlazaCache) Invalidate() {
	if c == nil {
		return
	}
	if callback, ok := c.onInvalidate.Load().(func()); ok && callback != nil {
		callback()
	}
}

var activeModelPlazaCache atomic.Pointer[ModelPlazaCache]

// RegisterModelPlazaCache registers the process-local handler cache. The
// application has one handler, while tests may construct several in sequence.
func RegisterModelPlazaCache(cache *ModelPlazaCache) {
	activeModelPlazaCache.Store(cache)
}

// InvalidateModelPlazaCache is safe to call from mutation services that are
// assembled independently of the HTTP handler.
func InvalidateModelPlazaCache() {
	InvalidateGroupModelCapabilitiesCache()
	if cache := activeModelPlazaCache.Load(); cache != nil {
		cache.Invalidate()
	}
}
