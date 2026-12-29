package service

// GATEX-HOOK: OpenAI 403 cooldown hardening (Option A).
//
// 1. Plain-text proxy/Envoy disconnect 403s (non-JSON bodies such as
//    "upstream connect error or disconnect/reset before headers. reset reason:
//    connection termination") skip account-level 403 penalties and only fail over.
// 2. Concurrent 403s within the same 5-minute cooldown window are deduplicated
//    via an optional single-key Redis gate (SetNX + TTL) so a brief blip cannot
//    burn through all 3 strikes and permanently disable an account.
// 3. Manual provider recovery ("恢复调度") calls GatexClearRecoveredCaches to
//    clear the 403 counter, its cooldown gate, the temp-unsched cache, and the
//    in-process runtime scheduling block.

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"
)

// GatexOpenAI403CooldownReasonPrefix is the prefix upstream writes to
// accounts.temp_unschedulable_reason when parking an account on an OpenAI 403.
const GatexOpenAI403CooldownReasonPrefix = "OpenAI 403 temporary cooldown ("

// OpenAI403CooldownGate is an optional interface implemented by
// openAI403CounterCache to fold concurrent 403s within one cooldown window into
// a single strike using a single-key Redis SET NX EX command (no multi-key Lua).
type OpenAI403CooldownGate interface {
	TryAcquireOpenAI403CooldownGate(ctx context.Context, accountID int64, ttl time.Duration) (bool, error)
}

// gatexIsProxyDisconnect403 reports whether a 403 response body is a non-JSON
// proxy/gateway disconnect message rather than an account permission error.
// Valid JSON bodies are never exempted because they may echo user prompts or
// carry structured upstream error payloads.
func gatexIsProxyDisconnect403(responseBody []byte) bool {
	trimmed := bytes.TrimSpace(responseBody)
	if len(trimmed) == 0 || json.Valid(trimmed) {
		return false
	}
	lower := strings.ToLower(string(trimmed))
	return strings.Contains(lower, "upstream connect error") ||
		strings.Contains(lower, "disconnect/reset before headers")
}

// gatexAcquireOpenAI403CooldownGate returns true when this 403 should proceed
// to increment the consecutive 403 counter, or false when another 403 already
// opened the current cooldown window (in which case this replica still installs
// the local runtime block and skips incrementing/escalating).
// Errors from the gate fail open to the existing counting behavior.
func (s *RateLimitService) gatexAcquireOpenAI403CooldownGate(ctx context.Context, account *Account) bool {
	if s == nil || account == nil || account.ID <= 0 {
		return true
	}
	gate, ok := s.openAI403CounterCache.(OpenAI403CooldownGate)
	if !ok {
		return true
	}
	ttl := CapAutoPauseDuration(time.Duration(openAI403CooldownMinutesDefault) * time.Minute)
	acquired, err := gate.TryAcquireOpenAI403CooldownGate(ctx, account.ID, ttl)
	if err != nil {
		slog.Warn("openai_403_cooldown_gate_failed", "account_id", account.ID, "error", err)
		return true
	}
	if !acquired {
		until := CapAutoPauseUntil(time.Now(), time.Now().Add(time.Duration(openAI403CooldownMinutesDefault)*time.Minute))
		s.notifyAccountSchedulingBlocked(account, until, "openai_403_temp")
		slog.Info("openai_403_cooldown_deduped", "account_id", account.ID)
		return false
	}
	return true
}

// GatexClearRecoveredCaches clears Redis and in-process scheduling caches after
// manual provider recovery ("恢复调度") clears the database state.
func (s *RateLimitService) GatexClearRecoveredCaches(ctx context.Context, accountID int64) {
	if s == nil || accountID <= 0 {
		return
	}
	s.ResetOpenAI403Counter(ctx, accountID)
	if s.tempUnschedCache != nil {
		if err := s.tempUnschedCache.DeleteTempUnsched(ctx, accountID); err != nil {
			slog.Warn("temp_unsched_cache_delete_failed", "account_id", accountID, "error", err)
		}
	}
	s.notifyAccountSchedulingBlockCleared(accountID)
}
