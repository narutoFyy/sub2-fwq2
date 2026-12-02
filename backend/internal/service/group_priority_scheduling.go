package service

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"sync"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	groupPriorityPermanent = "permanent"
	groupPriorityCacheTTL  = 5 * time.Second
	maxGroupPriorityHours  = 8760
)

type GroupPriorityScheduling struct {
	Enabled   bool       `json:"enabled"`
	ExpiresAt *time.Time `json:"expires_at"`
}

type GroupPrioritySchedulingUpdate struct {
	Mode  string `json:"mode"`
	Hours int    `json:"hours"`
}

type groupPriorityCacheEntry struct {
	mu        sync.Mutex
	value     GroupPriorityScheduling
	refreshAt time.Time
}

func groupPrioritySettingKey(groupID int64) string {
	return "group_priority_scheduling_" + strconv.FormatInt(groupID, 10)
}

func (p GroupPriorityScheduling) at(now time.Time) GroupPriorityScheduling {
	if p.ExpiresAt != nil && !now.Before(*p.ExpiresAt) {
		return GroupPriorityScheduling{}
	}
	return p
}

func (s *SettingService) readGroupPriorityScheduling(ctx context.Context, groupID int64) (GroupPriorityScheduling, error) {
	raw, err := s.settingRepo.GetValue(ctx, groupPrioritySettingKey(groupID))
	if errors.Is(err, ErrSettingNotFound) {
		return GroupPriorityScheduling{}, nil
	}
	if err != nil {
		return GroupPriorityScheduling{}, err
	}
	if raw == groupPriorityPermanent {
		return GroupPriorityScheduling{Enabled: true}, nil
	}
	expires, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return GroupPriorityScheduling{}, err
	}
	return GroupPriorityScheduling{Enabled: true, ExpiresAt: &expires}, nil
}

func (s *SettingService) GetGroupPriorityScheduling(ctx context.Context, groupID int64) (GroupPriorityScheduling, error) {
	value, err := s.readGroupPriorityScheduling(ctx, groupID)
	return value.at(time.Now()), err
}

func (s *SettingService) groupPriorityEntry(groupID int64) *groupPriorityCacheEntry {
	if cached, ok := s.groupPriorityCache.Load(groupID); ok {
		return cached.(*groupPriorityCacheEntry) //nolint:errcheck // This cache only stores *groupPriorityCacheEntry.
	}
	cached, _ := s.groupPriorityCache.LoadOrStore(groupID, &groupPriorityCacheEntry{})
	return cached.(*groupPriorityCacheEntry) //nolint:errcheck // This cache only stores *groupPriorityCacheEntry.
}

func (s *SettingService) UpdateGroupPriorityScheduling(ctx context.Context, groupID int64, update GroupPrioritySchedulingUpdate) (GroupPriorityScheduling, error) {
	invalid := infraerrors.BadRequest("INVALID_GROUP_PRIORITY_SCHEDULING", "Choose off, permanent, or a duration of 1–8760 hours")
	if (update.Mode == "timed" && (update.Hours < 1 || update.Hours > maxGroupPriorityHours)) || (update.Mode != "timed" && update.Hours != 0) {
		return GroupPriorityScheduling{}, invalid
	}
	entry := s.groupPriorityEntry(groupID)
	entry.mu.Lock()
	defer entry.mu.Unlock()
	key := groupPrioritySettingKey(groupID)
	var value GroupPriorityScheduling
	var err error
	switch update.Mode {
	case "off":
		err = s.settingRepo.Delete(ctx, key)
	case "permanent":
		value.Enabled = true
		err = s.settingRepo.Set(ctx, key, groupPriorityPermanent)
	case "timed":
		expires := time.Now().UTC().Add(time.Duration(update.Hours) * time.Hour)
		value = GroupPriorityScheduling{Enabled: true, ExpiresAt: &expires}
		err = s.settingRepo.Set(ctx, key, expires.Format(time.RFC3339Nano))
	default:
		return GroupPriorityScheduling{}, invalid
	}
	if err != nil {
		return GroupPriorityScheduling{}, err
	}
	entry.value, entry.refreshAt = value, time.Now().Add(groupPriorityCacheTTL)
	return value, nil
}

func (s *SettingService) groupPrioritySchedulingEnabled(ctx context.Context, groupID *int64) bool {
	if s == nil || s.settingRepo == nil || groupID == nil || *groupID <= 0 || ctx.Err() != nil {
		return false
	}
	entry := s.groupPriorityEntry(*groupID)
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if now := time.Now(); now.Before(entry.refreshAt) {
		return entry.value.at(now).Enabled
	}
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	value, err := s.readGroupPriorityScheduling(readCtx, *groupID)
	now := time.Now()
	if err != nil {
		// Fall back to normal scheduling while the settings store is unavailable.
		slog.Warn("group priority scheduling read failed", "group_id", *groupID, "error", err)
		entry.value, entry.refreshAt = GroupPriorityScheduling{}, now.Add(time.Second)
		return false
	}
	entry.value, entry.refreshAt = value, now.Add(groupPriorityCacheTTL)
	return value.at(now).Enabled
}
