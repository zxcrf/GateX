package opsagent

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/SummerTea/agentkit"

	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Catalog is the platform catalog read by the ops agent: the same
// `Catalog.ListCallable` the console uses for the caller's member.
type Catalog interface {
	ListCallable(ctx context.Context, memberID, nativeUserID int64) ([]catalog.CallableModel, float64, error)
}

// GroupScopes reports which gateway groups are public or subscription groups
// (*grants.Service). A key outside them is never usable by the ops agent.
type GroupScopes interface {
	PublicGroup() (int64, string, bool)
	SubscriptionGroups() ([]int64, bool)
}

// APIKeys lists a user's gateway keys (teamsvc.APIKeyLister, backed by the
// upstream repository, which preloads each key's group).
type APIKeys interface {
	ListByUserID(ctx context.Context, userID int64, params pagination.PaginationParams, filters service.APIKeyListFilters) ([]service.APIKey, *pagination.PaginationResult, error)
}

// keyPageSize bounds how many of the administrator's keys are considered.
const keyPageSize = 200

// ModelOption is one model of the aggregated options response.
type ModelOption struct {
	Code          string `json:"code"`
	DisplayName   string `json:"display_name"`
	Vendor        string `json:"vendor"`
	Platform      string `json:"platform"`
	ContextWindow int    `json:"context_window"`
	Available     bool   `json:"available"`
	Description   string `json:"description"`
}

// KeyOption is one key summary. It never carries the plaintext key.
type KeyOption struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	MaskedKey string `json:"masked_key"`
	GroupID   *int64 `json:"group_id"`
	GroupName string `json:"group_name"`
}

// OptionsResponse is GET /api/options.
type OptionsResponse struct {
	Enabled       bool          `json:"enabled"`
	Models        []ModelOption `json:"models"`
	Keys          []KeyOption   `json:"keys"`
	DefaultModel  string        `json:"default_model"`
	DefaultKeyID  *int64        `json:"default_key_id"`
	SelectedKeyID *int64        `json:"selected_key_id"`
}

// isChatModel treats an unset model_type as chat, as the catalog does.
func isChatModel(m catalog.CallableModel) bool {
	return strings.TrimSpace(m.ModelType) == "" || m.ModelType == "chat"
}

func toModelOption(m catalog.CallableModel) ModelOption {
	return ModelOption{
		Code:          m.Code,
		DisplayName:   m.DisplayName,
		Vendor:        m.Vendor,
		Platform:      m.Platform,
		ContextWindow: m.ContextWindow,
		Available:     m.Available,
		Description:   m.Description,
	}
}

func modelOptions(models []catalog.CallableModel) []ModelOption {
	out := make([]ModelOption, 0, len(models))
	for _, m := range models {
		if isChatModel(m) {
			out = append(out, toModelOption(m))
		}
	}
	return out
}

// findModelOption returns the option behind code; an empty code means no match.
func findModelOption(options []ModelOption, code string) (ModelOption, bool) {
	code = strings.TrimSpace(code)
	if code == "" {
		return ModelOption{}, false
	}
	for _, m := range options {
		if m.Code == code {
			return m, true
		}
	}
	return ModelOption{}, false
}

// firstAvailableOption returns the first option that can serve.
func firstAvailableOption(options []ModelOption) (ModelOption, bool) {
	for _, m := range options {
		if m.Available {
			return m, true
		}
	}
	return ModelOption{}, false
}

// isNonChatModelID catches obvious non-chat models returned by the gateway that
// are absent from the catalog (image / embedding / rerank / audio / video).
func isNonChatModelID(id string) bool {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" || service.IsGPTImageGenerationModel(id) {
		return true
	}
	for _, marker := range []string{
		"embed", "rerank", "whisper", "tts", "speech", "transcribe",
		"audio", "video", "moderation", "dall-e", "dalle", "imagen",
		"image", "imagine", "sora", "veo", "midjourney", "flux",
	} {
		if strings.Contains(id, marker) {
			return true
		}
	}
	return false
}

// gatewayModelOptions maps the gateway's model ids to options, enriching known
// codes from the catalog and falling back to the group platform otherwise.
func gatewayModelOptions(ids []string, catalogModels []catalog.CallableModel, platform string) []ModelOption {
	byCode := make(map[string]catalog.CallableModel, len(catalogModels))
	for _, m := range catalogModels {
		byCode[m.Code] = m
	}
	out := make([]ModelOption, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if m, ok := byCode[id]; ok {
			if !isChatModel(m) || isNonChatModelID(id) {
				continue
			}
			opt := toModelOption(m)
			opt.Code = id
			if opt.DisplayName == "" {
				opt.DisplayName = id
			}
			if opt.ContextWindow <= 0 {
				opt.ContextWindow = defaultContextWindow
			}
			out = append(out, opt)
			continue
		}
		if isNonChatModelID(id) {
			continue
		}
		out = append(out, ModelOption{
			Code:          id,
			DisplayName:   id,
			Platform:      platform,
			ContextWindow: defaultContextWindow,
			Available:     true,
		})
	}
	return out
}

// preferredGroup reports whether groupID is the public or a subscription group.
func (s *Service) preferredGroup(groupID int64) bool {
	return s.allowedGroups()[groupID]
}

// modelsForKey resolves the models a single key may call: public/subscription
// keys keep the catalog callable list, every other group asks the gateway.
func (s *Service) modelsForKey(ctx context.Context, actor agentkit.Actor, key service.APIKey) ([]ModelOption, error) {
	catalogModels, err := s.callableFor(ctx, actor)
	if err != nil {
		return nil, err
	}
	if key.GroupID != nil && s.preferredGroup(*key.GroupID) {
		return modelOptions(catalogModels), nil
	}
	ids, err := s.gatewayModelIDs(ctx, key.Key)
	if err != nil {
		return nil, err
	}
	platform := ""
	if key.Group != nil {
		platform = key.Group.Platform
	}
	return gatewayModelOptions(ids, catalogModels, platform), nil
}

// allowedGroups is the set of groups a key may belong to: the public group plus
// every subscription plan group.
func (s *Service) allowedGroups() map[int64]bool {
	out := map[int64]bool{}
	if s.deps.Grants == nil {
		return out
	}
	if id, _, ok := s.deps.Grants.PublicGroup(); ok && id > 0 {
		out[id] = true
	}
	if ids, ok := s.deps.Grants.SubscriptionGroups(); ok {
		for _, id := range ids {
			if id > 0 {
				out[id] = true
			}
		}
	}
	return out
}

func keyUsable(key service.APIKey, now time.Time) bool {
	if key.Status != service.StatusActive {
		return false
	}
	if key.ExpiresAt != nil && !key.ExpiresAt.After(now) {
		return false
	}
	if key.GroupID == nil || key.Group == nil || key.Group.Status != service.StatusActive {
		return false
	}
	// Pure Claude Code groups reject non-Claude-Code clients, so the ops agent
	// cannot use them unless they fall back to another group.
	if key.Group.ClaudeCodeOnly && key.Group.FallbackGroupID == nil {
		return false
	}
	// The in-process gateway call carries no client IP, and the gateway denies
	// any IP rule (whitelist or blacklist) when the client IP is empty, so such a
	// key can never be used; never offer one.
	if len(key.IPWhitelist) > 0 || len(key.IPBlacklist) > 0 {
		return false
	}
	return strings.TrimSpace(key.Key) != ""
}

// usableKeys lists the caller's effective keys, public/subscription groups
// first, newest use first as upstream orders them.
func (s *Service) usableKeys(ctx context.Context, nativeUserID int64, now time.Time) ([]service.APIKey, error) {
	if s.deps.APIKeys == nil {
		return nil, errDependencyMissing
	}
	keys, _, err := s.deps.APIKeys.ListByUserID(ctx, nativeUserID,
		pagination.PaginationParams{Page: 1, PageSize: keyPageSize},
		service.APIKeyListFilters{Status: service.StatusActive})
	if err != nil {
		return nil, err
	}
	out := make([]service.APIKey, 0, len(keys))
	for _, key := range keys {
		if keyUsable(key, now) {
			out = append(out, key)
		}
	}
	preferred := s.allowedGroups()
	sort.SliceStable(out, func(i, j int) bool {
		pi := out[i].GroupID != nil && preferred[*out[i].GroupID]
		pj := out[j].GroupID != nil && preferred[*out[j].GroupID]
		return pi && !pj
	})
	return out, nil
}

func toKeyOption(key service.APIKey) KeyOption {
	out := KeyOption{ID: key.ID, Name: key.Name, MaskedKey: maskKey(key.Key), GroupID: key.GroupID}
	if key.Group != nil {
		out.GroupName = key.Group.Name
	}
	return out
}

// maskKey mirrors upstream's display masking: never more than the first and last
// four characters, and never the whole key.
func maskKey(key string) string {
	key = strings.TrimSpace(key)
	switch {
	case len(key) >= 24:
		return key[:4] + "****" + key[len(key)-4:]
	case len(key) >= 12:
		return key[:4] + "****"
	default:
		return "****"
	}
}

// callableFor reads the caller's callable models; the member id comes from the
// resolver's actor meta, so a caller without an active membership is refused.
func (s *Service) callableFor(ctx context.Context, actor agentkit.Actor) ([]catalog.CallableModel, error) {
	if s.deps.Catalog == nil {
		return nil, errDependencyMissing
	}
	memberID, okMember := actorMetaInt64(actor, "member_id")
	nativeUserID, okUser := actorMetaInt64(actor, "native_user_id")
	if !okMember || !okUser {
		return nil, errNoMember
	}
	models, _, err := s.deps.Catalog.ListCallable(ctx, memberID, nativeUserID)
	if err != nil {
		return nil, err
	}
	return models, nil
}
