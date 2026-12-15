//go:build unit

package service

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateCreateAPIKeyRequestNumericLimits(t *testing.T) {
	positiveExpiry := 1
	require.NoError(t, validateCreateAPIKeyRequest(CreateAPIKeyRequest{
		Quota: 1e100, RateLimit5h: 1e100, ExpiresInDays: &positiveExpiry,
	}))
	require.NoError(t, validateCreateAPIKeyRequest(CreateAPIKeyRequest{}))

	invalidExpiry := 0
	tests := []CreateAPIKeyRequest{
		{Quota: -1},
		{Quota: math.NaN()},
		{Quota: math.Inf(1)},
		{RateLimit5h: -1},
		{RateLimit1d: math.NaN()},
		{RateLimit7d: math.Inf(-1)},
		{ExpiresInDays: &invalidExpiry},
	}
	for _, req := range tests {
		require.Error(t, validateCreateAPIKeyRequest(req))
	}
}

func TestValidateUpdateAPIKeyRequestNumericLimits(t *testing.T) {
	zero, large, negative, nan, inf := 0.0, 1e100, -1.0, math.NaN(), math.Inf(1)
	require.NoError(t, validateUpdateAPIKeyRequest(UpdateAPIKeyRequest{Quota: &zero, RateLimit7d: &large}))

	for _, req := range []UpdateAPIKeyRequest{
		{Quota: &negative},
		{RateLimit5h: &nan},
		{RateLimit1d: &inf},
		{RateLimit7d: &negative},
	} {
		require.Error(t, validateUpdateAPIKeyRequest(req))
	}
}

// 自定义 Key 的格式校验：16 至 MaxAPIKeyCredentialBytes 个字符，只含字母、数字、下划线、连字符和点。
// 超过上限的 Key 网关鉴权直接拒绝、api_keys.key 列也存不下，必须在建 Key 时以 400 拒绝，而不是写库时报内部错误。
func TestValidateCustomKeyBounds(t *testing.T) {
	svc := &APIKeyService{}
	require.NoError(t, svc.ValidateCustomKey(strings.Repeat("a", 16)))
	require.NoError(t, svc.ValidateCustomKey("sk-"+strings.Repeat("A1_-", 31)+"z"))
	require.NoError(t, svc.ValidateCustomKey(strings.Repeat("x", MaxAPIKeyCredentialBytes)))
	require.NoError(t, svc.ValidateCustomKey("MM2.0123456789abcdef"))

	require.ErrorIs(t, svc.ValidateCustomKey(strings.Repeat("a", 15)), ErrAPIKeyTooShort)
	require.ErrorIs(t, svc.ValidateCustomKey(""), ErrAPIKeyTooShort)
	require.ErrorIs(t, svc.ValidateCustomKey(strings.Repeat("x", MaxAPIKeyCredentialBytes+1)), ErrAPIKeyTooLong)
	for _, bad := range []string{"sk-has space-0123456789", "sk-0123456789abcdef\n", "sk-0123456789/abcdef", "sk-0123456789abcdé", "sk-0123456789abcdef="} {
		require.ErrorIs(t, svc.ValidateCustomKey(bad), ErrAPIKeyInvalidChars, bad)
	}
}

// 超长的自定义 Key 在查重、计数之前就被拒绝，不会落库。
func TestAPIKeyServiceCreate_RejectsOverlongCustomKey(t *testing.T) {
	repo, cache := newCreateLimitStubs()
	svc := newCreateLimitService(repo, cache, 0, 0)
	long := "sk-" + strings.Repeat("a", MaxAPIKeyCredentialBytes)

	_, err := svc.Create(context.Background(), 7, CreateAPIKeyRequest{Name: "k", CustomKey: &long})
	require.ErrorIs(t, err, ErrAPIKeyTooLong)
	require.Empty(t, repo.created)
}
