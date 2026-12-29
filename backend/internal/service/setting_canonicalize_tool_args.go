package service

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/jsoncanon"
	"golang.org/x/sync/singleflight"
)

// 对话重排（Chat Completions tools / tool_calls 参数 JSON 键序规范化）运行时开关。
//
// 只有三种模式：
//   - off：默认，请求体原样转发；
//   - allowlist：仅对白名单 API Key 生效；
//   - all：对全部 API Key 生效。
//
// 配置存于 settings 表，进程内缓存 canonicalizeToolArgsCacheTTL；本机保存后立即生效，
// 其他实例在 TTL 内自动收敛。

// CanonicalizeToolCallArgumentsSettings 是对话重排的管理端配置。
type CanonicalizeToolCallArgumentsSettings struct {
	Mode      jsoncanon.Mode `json:"mode"`
	APIKeyIDs []int64        `json:"api_key_ids"`
}

type cachedCanonicalizeToolArgsSettings struct {
	mode      jsoncanon.Mode
	apiKeyIDs map[int64]struct{}
	expiresAt int64 // unix nano
}

var (
	canonicalizeToolArgsCache atomic.Value // *cachedCanonicalizeToolArgsSettings
	canonicalizeToolArgsSF    singleflight.Group
)

const (
	canonicalizeToolArgsCacheTTL  = 15 * time.Second
	canonicalizeToolArgsErrorTTL  = 5 * time.Second
	canonicalizeToolArgsDBTimeout = 5 * time.Second
	canonicalizeToolArgsSFKey     = "canonicalize_tool_args"
)

// ResetCanonicalizeToolCallArgumentsCacheForTest 清空进程内缓存（仅用于测试）。
func ResetCanonicalizeToolCallArgumentsCacheForTest() {
	canonicalizeToolArgsSF.Forget(canonicalizeToolArgsSFKey)
	canonicalizeToolArgsCache.Store((*cachedCanonicalizeToolArgsSettings)(nil))
}

// parseCanonicalizeMode 只接受 off / allowlist / all；其他值（含 shadow）一律视为 off。
func parseCanonicalizeMode(raw string) (jsoncanon.Mode, bool) {
	mode, ok := jsoncanon.ParseMode(raw)
	if !ok || mode == jsoncanon.ModeShadow {
		return jsoncanon.ModeOff, false
	}
	return mode, true
}

func parseCanonicalizeAPIKeyIDs(raw string) map[int64]struct{} {
	ids := make(map[int64]struct{})
	for _, part := range strings.Split(raw, ",") {
		token := strings.TrimSpace(part)
		if token == "" {
			continue
		}
		id, err := strconv.ParseInt(token, 10, 64)
		if err != nil || id <= 0 {
			slog.Warn("ignoring invalid canonicalize_tool_call_arguments_api_key_ids entry", "entry", token)
			continue
		}
		ids[id] = struct{}{}
	}
	return ids
}

func sortedCanonicalizeAPIKeyIDs(set map[int64]struct{}) []int64 {
	out := make([]int64, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (s *SettingService) loadCanonicalizeToolArgs(ctx context.Context) (*cachedCanonicalizeToolArgsSettings, error) {
	values, err := s.settingRepo.GetMultiple(ctx, []string{
		SettingKeyCanonicalizeToolCallArgumentsMode,
		SettingKeyCanonicalizeToolCallArgumentsAPIKeyIDs,
	})
	if err != nil {
		return nil, err
	}
	mode, _ := parseCanonicalizeMode(values[SettingKeyCanonicalizeToolCallArgumentsMode])
	return &cachedCanonicalizeToolArgsSettings{
		mode:      mode,
		apiKeyIDs: parseCanonicalizeAPIKeyIDs(values[SettingKeyCanonicalizeToolCallArgumentsAPIKeyIDs]),
	}, nil
}

func (s *SettingService) canonicalizeToolArgsCached(ctx context.Context) *cachedCanonicalizeToolArgsSettings {
	if cached, ok := canonicalizeToolArgsCache.Load().(*cachedCanonicalizeToolArgsSettings); ok && cached != nil &&
		time.Now().UnixNano() < cached.expiresAt {
		return cached
	}
	val, _, _ := canonicalizeToolArgsSF.Do(canonicalizeToolArgsSFKey, func() (any, error) {
		prior, _ := canonicalizeToolArgsCache.Load().(*cachedCanonicalizeToolArgsSettings)
		if prior != nil && time.Now().UnixNano() < prior.expiresAt {
			return prior, nil
		}
		dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), canonicalizeToolArgsDBTimeout)
		defer cancel()
		loaded, err := s.loadCanonicalizeToolArgs(dbCtx)
		if err != nil {
			// 读库失败：沿用上一次的配置（没有则视为 off），短 TTL 后重试。
			slog.Warn("failed to load canonicalize_tool_call_arguments settings", "error", err)
			loaded = &cachedCanonicalizeToolArgsSettings{mode: jsoncanon.ModeOff}
			if prior != nil {
				loaded.mode, loaded.apiKeyIDs = prior.mode, prior.apiKeyIDs
			}
			loaded.expiresAt = time.Now().Add(canonicalizeToolArgsErrorTTL).UnixNano()
		} else {
			loaded.expiresAt = time.Now().Add(canonicalizeToolArgsCacheTTL).UnixNano()
		}
		canonicalizeToolArgsCache.Store(loaded)
		return loaded, nil
	})
	if cached, ok := val.(*cachedCanonicalizeToolArgsSettings); ok && cached != nil {
		return cached
	}
	return &cachedCanonicalizeToolArgsSettings{mode: jsoncanon.ModeOff}
}

// ShouldCanonicalizeToolCallArguments 返回该 API Key 的请求是否需要做对话重排（热路径，读进程内缓存）。
func (s *SettingService) ShouldCanonicalizeToolCallArguments(ctx context.Context, apiKeyID int64) bool {
	if s == nil || s.settingRepo == nil {
		return false
	}
	cached := s.canonicalizeToolArgsCached(ctx)
	switch cached.mode {
	case jsoncanon.ModeAll:
		return true
	case jsoncanon.ModeAllowlist:
		_, ok := cached.apiKeyIDs[apiKeyID]
		return ok
	default:
		return false
	}
}

// GetCanonicalizeToolCallArgumentsSettings 直接读库返回当前配置（管理端使用）。
func (s *SettingService) GetCanonicalizeToolCallArgumentsSettings(ctx context.Context) (*CanonicalizeToolCallArgumentsSettings, error) {
	if s == nil || s.settingRepo == nil {
		return nil, fmt.Errorf("setting repository unavailable")
	}
	loaded, err := s.loadCanonicalizeToolArgs(ctx)
	if err != nil {
		return nil, fmt.Errorf("get canonicalize_tool_call_arguments settings: %w", err)
	}
	return &CanonicalizeToolCallArgumentsSettings{Mode: loaded.mode, APIKeyIDs: sortedCanonicalizeAPIKeyIDs(loaded.apiKeyIDs)}, nil
}

// SetCanonicalizeToolCallArgumentsSettings 校验并保存配置，本机缓存立即生效。
func (s *SettingService) SetCanonicalizeToolCallArgumentsSettings(ctx context.Context, settings *CanonicalizeToolCallArgumentsSettings) (*CanonicalizeToolCallArgumentsSettings, error) {
	if s == nil || s.settingRepo == nil {
		return nil, fmt.Errorf("setting repository unavailable")
	}
	if settings == nil {
		return nil, fmt.Errorf("settings cannot be nil")
	}
	mode, ok := parseCanonicalizeMode(string(settings.Mode))
	if !ok {
		return nil, fmt.Errorf("invalid mode %q: must be off, allowlist or all", settings.Mode)
	}
	idSet := make(map[int64]struct{}, len(settings.APIKeyIDs))
	for _, id := range settings.APIKeyIDs {
		if id <= 0 {
			return nil, fmt.Errorf("invalid api key id %d", id)
		}
		idSet[id] = struct{}{}
	}
	if mode == jsoncanon.ModeAllowlist && len(idSet) == 0 {
		return nil, fmt.Errorf("api_key_ids must not be empty when mode is allowlist")
	}
	ids := sortedCanonicalizeAPIKeyIDs(idSet)
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	if err := s.settingRepo.SetMultiple(ctx, map[string]string{
		SettingKeyCanonicalizeToolCallArgumentsMode:      string(mode),
		SettingKeyCanonicalizeToolCallArgumentsAPIKeyIDs: strings.Join(parts, ","),
	}); err != nil {
		return nil, fmt.Errorf("persist canonicalize_tool_call_arguments settings: %w", err)
	}
	canonicalizeToolArgsSF.Forget(canonicalizeToolArgsSFKey)
	canonicalizeToolArgsCache.Store(&cachedCanonicalizeToolArgsSettings{
		mode:      mode,
		apiKeyIDs: idSet,
		expiresAt: time.Now().Add(canonicalizeToolArgsCacheTTL).UnixNano(),
	})
	return &CanonicalizeToolCallArgumentsSettings{Mode: mode, APIKeyIDs: ids}, nil
}
