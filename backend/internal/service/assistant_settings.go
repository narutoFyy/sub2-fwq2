package service

import (
	"context"
	"encoding/json"

	"github.com/Wei-Shaw/sub2api/internal/assistant"
	"github.com/google/uuid"
)

const assistantSetting = "customer_assistant"

func parseAssistantConfig(raw string) assistant.Config {
	cfg := assistant.Defaults()
	if raw == "" {
		return cfg
	}
	if json.Unmarshal([]byte(raw), &cfg) != nil || !cfg.Valid() {
		return assistant.Defaults()
	}
	return cfg
}
func (s *SettingService) AssistantConfig(ctx context.Context) (assistant.Config, error) {
	data, e := s.settingRepo.GetMultiple(ctx, []string{assistantSetting})
	if e != nil {
		return assistant.Config{}, e
	}
	return parseAssistantConfig(data[assistantSetting]), nil
}
func (s *SettingService) SetAssistantConfig(ctx context.Context, c assistant.Config) error {
	if !c.Valid() {
		return assistant.ErrInvalid
	}
	c.Revision = uuid.NewString()
	raw, e := json.Marshal(c)
	if e != nil {
		return e
	}
	if e = s.settingRepo.Set(ctx, assistantSetting, string(raw)); e == nil && s.onUpdate != nil {
		s.onUpdate()
	}
	return e
}
