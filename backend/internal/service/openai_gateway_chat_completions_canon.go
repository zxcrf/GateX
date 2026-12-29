package service

import (
	"context"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/jsoncanon"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"go.uber.org/zap"
)

// CanonicalizeChatCompletionsBodyIfEnabled 对话重排：开关对该 API Key 生效时，
// 对 Chat Completions 请求体中的 tools[*] 与历史 messages[*].tool_calls[*].function.arguments
// 做确定性 JSON 键序规范化，使同一会话多轮请求的前缀字节稳定，提高上游 prompt cache 命中。
// 未开启、无需处理或任何异常时原样返回 body（fail-open）。
func (s *OpenAIGatewayService) CanonicalizeChatCompletionsBodyIfEnabled(ctx context.Context, apiKeyID int64, body []byte) []byte {
	if s == nil || s.settingService == nil || len(body) == 0 {
		return body
	}
	if !s.settingService.ShouldCanonicalizeToolCallArguments(ctx, apiKeyID) {
		return body
	}
	if !jsoncanon.MayNeedCanonicalization(body) {
		return body
	}
	start := time.Now()
	out, stats := jsoncanon.CanonicalizeChatCompletionsBody(body, jsoncanon.DefaultMaxCanonicalBodyBytes)
	logCanonicalizeChatCompletionsStats(apiKeyID, stats, time.Since(start).Microseconds())
	return out
}

func logCanonicalizeChatCompletionsStats(apiKeyID int64, stats jsoncanon.Stats, durationUs int64) {
	hasAnomaly := stats.SkippedInvalidBody > 0 ||
		stats.SkippedTooLarge > 0 ||
		stats.SkippedInvalidUTF8 > 0 ||
		stats.SkippedOffsetMismatch > 0 ||
		stats.SkippedDuplicateKey > 0 ||
		stats.SkippedDepth > 0
	hasActivity := stats.RewrittenTools > 0 ||
		stats.RewrittenCalls > 0 ||
		stats.SkippedInvalidTool > 0 ||
		stats.SkippedInvalidArg > 0 ||
		hasAnomaly
	if !hasActivity {
		return
	}
	fields := []zap.Field{
		zap.Int64("api_key_id", apiKeyID),
		zap.Int("total_tools", stats.TotalTools),
		zap.Int("rewritten_tools", stats.RewrittenTools),
		zap.Int("reordered_tools", stats.ReorderedTools),
		zap.Int("skipped_invalid_tool", stats.SkippedInvalidTool),
		zap.Int("total_calls", stats.TotalCalls),
		zap.Int("rewritten_calls", stats.RewrittenCalls),
		zap.Int("reordered_calls", stats.ReorderedCalls),
		zap.Int("skipped_invalid_body", stats.SkippedInvalidBody),
		zap.Int("skipped_too_large", stats.SkippedTooLarge),
		zap.Int("skipped_invalid_utf8", stats.SkippedInvalidUTF8),
		zap.Int("skipped_offset_mismatch", stats.SkippedOffsetMismatch),
		zap.Int("skipped_invalid_arg", stats.SkippedInvalidArg),
		zap.Int("skipped_duplicate_key", stats.SkippedDuplicateKey),
		zap.Int("skipped_depth", stats.SkippedDepth),
		zap.Int("bytes_delta", stats.BytesDelta),
		zap.Int64("duration_us", durationUs),
	}
	if hasAnomaly {
		logger.L().Warn("openai_chat_completions.canonicalize_tool_args", fields...)
		return
	}
	logger.L().Debug("openai_chat_completions.canonicalize_tool_args", fields...)
}
