package service

import (
	"context"
	"math"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/assistant"
)

// Run native validation, account/catalog lookups, generation and the hourly
// gate before acquiring the receipt transaction's connection.
func (s *APIKeyService) CreateAssistantKey(ctx context.Context, a assistant.AuthSubject, store assistant.Store, id string, p assistant.KeyPayload) (assistant.Receipt, string, error) {
	if !a.Valid() || !assistant.ValidName(p.Name) || len(p.GroupIDs) == 0 || len(p.GroupIDs) > MaxAPIKeyGroups {
		return assistant.Receipt{}, "", assistant.ErrInvalid
	}
	key, err := s.prepareCreate(ctx, a.UserID, CreateAPIKeyRequest{Name: p.Name, GroupIDs: p.GroupIDs})
	if err != nil {
		return assistant.Receipt{}, "", err
	}
	receipt, err := store.WriteKey(ctx, a, id, p, key.Key, int64(s.cfg.APIKeyCreate.MaxActivePerUser))
	if err != nil {
		return assistant.Receipt{}, "", err
	}
	s.InvalidateAuthCacheByKey(ctx, key.Key)
	return receipt, key.Key, nil
}

// The refund watermark for affiliate clawbacks is denominated in credited
// units. Only a confirmed gateway amount can replace the provider calculation.
func AssistantNetPaid(amount, paid, refund float64, currency string, settled *float64) float64 {
	if paid <= 0 || amount <= 0 || refund >= amount {
		return 0
	}
	order := &dbent.PaymentOrder{ProviderSnapshot: map[string]any{"currency": currency}}
	refunded := calculateGatewayRefundAmount(amount, paid, refund, PaymentOrderCurrency(order))
	if settled != nil && *settled >= 0 {
		refunded = *settled
	}
	return math.Max(0, paid-refunded)
}
