package httpapi

import (
	"context"
	"sort"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/qos"
	"github.com/Wei-Shaw/sub2api/internal/gatex/ratelimit"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

// ratePolicySummaryDTO is the static snapshot summary of a rate-limit policy
// attached to list rows (zero Redis I/O).
type ratePolicySummaryDTO struct {
	ID                 int64         `json:"id"`
	Name               string        `json:"name"`
	Source             string        `json:"source"`
	ActiveScheduleName string        `json:"active_schedule_name,omitempty"`
	RequestRules       []rateRuleDTO `json:"request_rules"`
	TokenRules         []rateRuleDTO `json:"token_rules"`
}

// keyGovernanceSummaryDTO is the static rate-limit and (platform-only) QoS
// summary for one key row on GET /team/teams/:id/keys (zero Redis I/O).
type keyGovernanceSummaryDTO struct {
	EffectiveConcurrency int                   `json:"effective_concurrency"`
	QoSEnabled           bool                  `json:"qos_enabled,omitempty"`
	MemberConcurrency    int                   `json:"member_concurrency"`
	MemberRPMLimit       int                   `json:"member_rpm_limit"`
	KeyPolicy            *ratePolicySummaryDTO `json:"key_policy,omitempty"`
	MemberPolicy         *ratePolicySummaryDTO `json:"member_policy,omitempty"`
	QueueCode            string                `json:"queue_code,omitempty"`
	QueueName            string                `json:"queue_name,omitempty"`
	QueueSource          string                `json:"queue_source,omitempty"`
	PerKeyMax            int                   `json:"per_key_max,omitempty"`
	PerKeyOverridden     bool                  `json:"per_key_overridden,omitempty"`
	PerUserMax           int                   `json:"per_user_max,omitempty"`
	IsVIP                bool                  `json:"is_vip,omitempty"`
	VIPSource            string                `json:"vip_source,omitempty"`
}

// memberGovernanceSummaryDTO is the static (platform-only) QoS, rate-limit,
// and key-override summary for one member row on GET /team/teams/:id/limits
// (zero Redis I/O).
type memberGovernanceSummaryDTO struct {
	EffectiveConcurrency int           `json:"effective_concurrency"`
	QoSEnabled           bool          `json:"qos_enabled,omitempty"`
	QueueCode            string        `json:"queue_code,omitempty"`
	QueueName            string        `json:"queue_name,omitempty"`
	QueueSource          string        `json:"queue_source,omitempty"`
	PerUserMax           int           `json:"per_user_max,omitempty"`
	PerKeyMax            int           `json:"per_key_max,omitempty"`
	IsVIP                bool          `json:"is_vip,omitempty"`
	ActiveScheduleName   string        `json:"active_schedule_name,omitempty"`
	RequestRules         []rateRuleDTO `json:"request_rules"`
	TokenRules           []rateRuleDTO `json:"token_rules"`
	KeyCount             int           `json:"key_count"`
	CustomRuleKeyCount   int           `json:"custom_rule_key_count"`
}

// desensitizedRateWindowDTO exposes live usage counters to regular members
// without policy names, queue details, or internal layer terminology.
type desensitizedRateWindowDTO struct {
	RequestUsage     []rateUsageDTO `json:"request_usage"`
	TokenUsage       []rateUsageDTO `json:"token_usage"`
	UsageUnavailable bool           `json:"usage_unavailable"`
}

// myKeyLimitSummaryDTO is the static resolved ceiling for one of the caller's
// own keys on GET /team/me/limits (strictly desensitized).
type myKeyLimitSummaryDTO struct {
	APIKeyID             int64         `json:"api_key_id"`
	EffectiveConcurrency int           `json:"effective_concurrency"`
	HasCustomRate        bool          `json:"has_custom_rate"`
	ActiveScheduleName   string        `json:"active_schedule_name,omitempty"`
	RequestRules         []rateRuleDTO `json:"request_rules"`
	TokenRules           []rateRuleDTO `json:"token_rules"`
}

type myLimitsDTO struct {
	EffectiveConcurrency int                    `json:"effective_concurrency"`
	BaseRPM              int                    `json:"base_rpm"`
	BaseRPMUsed          int                    `json:"base_rpm_used"`
	BaseRPMUnavailable   bool                   `json:"base_rpm_unavailable"`
	ActiveScheduleName   string                 `json:"active_schedule_name,omitempty"`
	RequestUsage         []rateUsageDTO         `json:"request_usage"`
	TokenUsage           []rateUsageDTO         `json:"token_usage"`
	UsageUnavailable     bool                   `json:"usage_unavailable"`
	Keys                 []myKeyLimitSummaryDTO `json:"keys"`
}

type myKeyLimitsDetailDTO struct {
	APIKeyID             int64                      `json:"api_key_id"`
	Name                 string                     `json:"name"`
	MaskedKey            string                     `json:"masked_key"`
	Status               string                     `json:"status"`
	Quota                float64                    `json:"quota"`
	QuotaUsed            float64                    `json:"quota_used"`
	RateLimit5h          float64                    `json:"rate_limit_5h"`
	RateLimit1d          float64                    `json:"rate_limit_1d"`
	RateLimit7d          float64                    `json:"rate_limit_7d"`
	Usage5h              float64                    `json:"usage_5h"`
	Usage1d              float64                    `json:"usage_1d"`
	Usage7d              float64                    `json:"usage_7d"`
	EffectiveConcurrency int                        `json:"effective_concurrency"`
	MemberConcurrency    int                        `json:"member_concurrency"`
	ActiveScheduleName   string                     `json:"active_schedule_name,omitempty"`
	BaseRPM              int                        `json:"base_rpm"`
	BaseRPMUsed          int                        `json:"base_rpm_used"`
	BaseRPMUnavailable   bool                       `json:"base_rpm_unavailable"`
	KeyWindows           *desensitizedRateWindowDTO `json:"key_windows,omitempty"`
	AccountWindows       *desensitizedRateWindowDTO `json:"account_windows,omitempty"`
}

type queueParamsDTO struct {
	MinPct            int    `json:"min_pct"`
	MaxPct            int    `json:"max_pct"`
	HardReserve       bool   `json:"hard_reserve"`
	OverflowMode      string `json:"overflow_mode"`
	RoutingPolicyName string `json:"routing_policy_name"`
}

type adminKeyQoSGovernanceDTO struct {
	Enabled          bool            `json:"enabled"`
	QueueID          int64           `json:"queue_id,omitempty"`
	QueueCode        string          `json:"queue_code,omitempty"`
	QueueName        string          `json:"queue_name,omitempty"`
	QueuePriority    int             `json:"queue_priority,omitempty"`
	QueueSource      string          `json:"queue_source,omitempty"`
	IsVIP            bool            `json:"is_vip"`
	VIPSource        string          `json:"vip_source,omitempty"`
	PerKeyMax        int             `json:"per_key_max"`
	PerKeyOverridden bool            `json:"per_key_overridden"`
	PerUserMax       int             `json:"per_user_max"`
	QueueParams      *queueParamsDTO `json:"queue_params,omitempty"`
}

type adminKeyGovernanceDTO struct {
	Key                  keyDTO                    `json:"key"`
	EffectiveConcurrency int                       `json:"effective_concurrency"`
	AccountConcurrency   int                       `json:"account_concurrency"`
	MemberConcurrency    int                       `json:"member_concurrency"`
	BaseRPM              int                       `json:"base_rpm"`
	BaseRPMUsed          int                       `json:"base_rpm_used"`
	BaseRPMUnavailable   bool                      `json:"base_rpm_unavailable"`
	APIKeyRate           *rateSubjectDTO           `json:"api_key_rate"`
	MemberRate           *rateSubjectDTO           `json:"member_rate"`
	QoS                  *adminKeyQoSGovernanceDTO `json:"qos,omitempty"`
}

type adminMemberKeySummaryDTO struct {
	ID                   int64  `json:"id"`
	Name                 string `json:"name"`
	MaskedKey            string `json:"masked_key"`
	Status               string `json:"status"`
	EffectiveConcurrency int    `json:"effective_concurrency"`
	HasCustomPolicy      bool   `json:"has_custom_policy"`
	CustomPolicyName     string `json:"custom_policy_name,omitempty"`
	HasCustomQueue       bool   `json:"has_custom_queue,omitempty"`
	QueueName            string `json:"queue_name,omitempty"`
	PerKeyMax            int    `json:"per_key_max,omitempty"`
	PerKeyOverridden     bool   `json:"per_key_overridden,omitempty"`
	PerUserMax           int    `json:"per_user_max,omitempty"`
	IsVIP                bool   `json:"is_vip,omitempty"`
}

type adminMemberGovernanceDTO struct {
	Member               memberLimitsDTO            `json:"member"`
	EffectiveConcurrency int                        `json:"effective_concurrency"`
	BaseRPM              int                        `json:"base_rpm"`
	BaseRPMUsed          int                        `json:"base_rpm_used"`
	BaseRPMUnavailable   bool                       `json:"base_rpm_unavailable"`
	Rate                 *rateSubjectDTO            `json:"rate"`
	QoS                  *adminKeyQoSGovernanceDTO  `json:"qos,omitempty"`
	Keys                 []adminMemberKeySummaryDTO `json:"keys"`
}

func (a *API) policySummary(e ratelimit.Effective) *ratePolicySummaryDTO {
	if e.Policy == nil {
		return nil
	}
	rules, _, schedName := a.d.RateLimits.ActiveRulesOf(e)
	return &ratePolicySummaryDTO{
		ID:                 e.Policy.ID,
		Name:               e.Policy.Name,
		Source:             string(e.Source),
		ActiveScheduleName: schedName,
		RequestRules:       toRules(rules.Request),
		TokenRules:         toRules(rules.Token),
	}
}

func (a *API) qosDetail(nativeUserID, gatexUserID, apiKeyID int64) qos.EffectiveDetail {
	if a.d.QoS == nil {
		return qos.EffectiveDetail{GlobalMode: qos.ModeOff, QueueSource: "default", VIPSource: "none"}
	}
	return a.d.QoS.ResolveEffectiveDetail(nativeUserID, gatexUserID, apiKeyID)
}

func toAdminQoSGovernance(d qos.EffectiveDetail, platform bool) adminKeyQoSGovernanceDTO {
	out := adminKeyQoSGovernanceDTO{
		Enabled:          d.Enabled,
		QueueID:          d.QueueID,
		QueueCode:        d.QueueCode,
		QueueName:        d.QueueName,
		QueuePriority:    d.QueuePriority,
		QueueSource:      d.QueueSource,
		IsVIP:            d.IsVIP,
		VIPSource:        d.VIPSource,
		PerKeyMax:        d.PerKeyMax,
		PerKeyOverridden: d.PerKeyOverridden,
		PerUserMax:       d.PerUserMax,
	}
	if platform && d.Enabled {
		out.QueueParams = &queueParamsDTO{
			MinPct:            d.MinPct,
			MaxPct:            d.MaxPct,
			HardReserve:       d.HardReserve,
			OverflowMode:      d.OverflowMode,
			RoutingPolicyName: d.RoutingPolicyName,
		}
	}
	return out
}

func (a *API) readBaseRPM(ctx context.Context, nativeUserID int64, baseRPM int) (used int, unavailable bool) {
	if baseRPM <= 0 || nativeUserID <= 0 {
		return 0, false
	}
	if a.d.UserRPM == nil {
		return 0, true
	}
	val, err := a.d.UserRPM.GetUserRPM(ctx, nativeUserID)
	if err != nil {
		return 0, true
	}
	return val, false
}

func policy60sLimit(rules ratelimit.Rules) int64 {
	for _, r := range rules.Request {
		if r.WindowSeconds == 60 {
			return r.Limit
		}
	}
	return 0
}

func effectiveKeyConcurrency(perKeyMax, perUserMax int) int {
	if perKeyMax > 0 && perUserMax > 0 {
		if perUserMax < perKeyMax {
			return perUserMax
		}
		return perKeyMax
	}
	if perKeyMax > 0 {
		return perKeyMax
	}
	if perUserMax > 0 {
		return perUserMax
	}
	return 0
}

func hasMemberConflict(baseRPM int, rules ratelimit.Rules) bool {
	p60 := policy60sLimit(rules)
	return baseRPM > 0 && p60 > 0 && int64(baseRPM) < p60
}

func mergeStaticRules(keyRules, memberRules []ratelimit.Rule) []rateRuleDTO {
	byWin := make(map[int]int64, len(keyRules)+len(memberRules))
	for _, r := range memberRules {
		if cur, ok := byWin[r.WindowSeconds]; !ok || r.Limit < cur {
			byWin[r.WindowSeconds] = r.Limit
		}
	}
	for _, r := range keyRules {
		if cur, ok := byWin[r.WindowSeconds]; !ok || r.Limit < cur {
			byWin[r.WindowSeconds] = r.Limit
		}
	}
	wins := make([]int, 0, len(byWin))
	for w := range byWin {
		wins = append(wins, w)
	}
	sort.Ints(wins)
	out := make([]rateRuleDTO, 0, len(wins))
	for _, w := range wins {
		out = append(out, rateRuleDTO{Limit: byWin[w], WindowSeconds: w})
	}
	return out
}

func activeScheduleNameOf(v *ratelimit.SubjectView) string {
	if v == nil || v.Policy == nil || v.ActiveSchedule < 0 || v.ActiveSchedule >= len(v.Policy.Schedules) {
		return ""
	}
	return v.Policy.Schedules[v.ActiveSchedule].Name
}

func toDesensitizedWindow(v *ratelimit.SubjectView) *desensitizedRateWindowDTO {
	if v == nil || v.Policy == nil {
		return nil
	}
	if len(v.Request) == 0 && len(v.Token) == 0 {
		return nil
	}
	return &desensitizedRateWindowDTO{
		RequestUsage:     toRateUsage(v.Request),
		TokenUsage:       toRateUsage(v.Token),
		UsageUnavailable: v.UsageUnavailable,
	}
}

func (a *API) enrichTeamKeys(ctx context.Context, ks []teamsvc.KeyView, platform bool) []keyDTO {
	out := make([]keyDTO, len(ks))
	if len(ks) == 0 {
		return out
	}
	seen := make(map[int64]bool, len(ks))
	nativeIDs := make([]int64, 0, len(ks))
	for _, k := range ks {
		if k.NativeUserID > 0 && !seen[k.NativeUserID] {
			seen[k.NativeUserID] = true
			nativeIDs = append(nativeIDs, k.NativeUserID)
		}
	}
	limitsByNative, err := a.d.Team.NativeLimitsByIDs(ctx, nativeIDs)
	if err != nil {
		limitsByNative = map[int64]store.NativeLimits{}
	}
	for i, k := range ks {
		d := toKey(k)
		lim := limitsByNative[k.NativeUserID]
		qd := a.qosDetail(k.NativeUserID, k.GatexUserID, k.ID)
		effConc := lim.Concurrency
		if qd.Enabled {
			effConc = effectiveKeyConcurrency(qd.PerKeyMax, qd.PerUserMax)
		}
		var keyPol, memPol *ratePolicySummaryDTO
		if a.d.RateLimits != nil {
			keyPol = a.policySummary(a.d.RateLimits.PolicyOfKey(k.ID))
			memPol = a.policySummary(a.d.RateLimits.PolicyOfUser(k.NativeUserID))
		}
		g := &keyGovernanceSummaryDTO{
			EffectiveConcurrency: effConc,
			MemberConcurrency:    lim.Concurrency,
			MemberRPMLimit:       lim.RPMLimit,
			KeyPolicy:            keyPol,
			MemberPolicy:         memPol,
		}
		if platform {
			g.QoSEnabled = qd.Enabled
			g.QueueCode = qd.QueueCode
			g.QueueName = qd.QueueName
			g.QueueSource = qd.QueueSource
			g.PerKeyMax = qd.PerKeyMax
			g.PerKeyOverridden = qd.PerKeyOverridden
			g.PerUserMax = qd.PerUserMax
			g.IsVIP = qd.IsVIP
			g.VIPSource = qd.VIPSource
		}
		d.Governance = g
		out[i] = d
	}
	return out
}

func (a *API) listMemberLimitsConflict(ctx context.Context, actor teamsvc.Actor, teamID int64, q teamsvc.MemberLimitsQuery, pg pageParams) ([]teamsvc.MemberLimits, int, error) {
	var matched []teamsvc.MemberLimits
	for off := 0; ; off += store.MaxPageSize {
		pageQ := q
		pageQ.Page = store.Page{Limit: store.MaxPageSize, Offset: off}
		batch, _, err := a.d.Team.ListMemberLimitsQuery(ctx, actor, teamID, pageQ)
		if err != nil {
			return nil, 0, err
		}
		for _, l := range batch {
			var rules ratelimit.Rules
			if a.d.RateLimits != nil {
				rules, _, _ = a.d.RateLimits.ActiveRulesOf(a.d.RateLimits.PolicyOfUser(l.Member.NativeUserID))
			}
			if hasMemberConflict(l.RPMLimit, rules) {
				matched = append(matched, l)
			}
		}
		if len(batch) < store.MaxPageSize {
			break
		}
	}
	total := len(matched)
	start := (pg.Page - 1) * pg.Size
	if start >= total {
		return []teamsvc.MemberLimits{}, total, nil
	}
	end := start + pg.Size
	if end > total {
		end = total
	}
	return matched[start:end], total, nil
}

func (a *API) enrichMemberLimits(ctx context.Context, ls []teamsvc.MemberLimits, platform bool) []memberLimitsDTO {
	out := make([]memberLimitsDTO, len(ls))
	if len(ls) == 0 {
		return out
	}
	nativeIDs := make([]int64, len(ls))
	for i, l := range ls {
		nativeIDs[i] = l.Member.NativeUserID
	}
	keysByNative, err := a.d.Team.ListKeyIDsByNativeUserIDs(ctx, nativeIDs)
	if err != nil {
		keysByNative = map[int64][]int64{}
	}
	for i, l := range ls {
		d := a.memberLimitsRow(l)
		qd := a.qosDetail(l.Member.NativeUserID, l.Member.GatexUserID, 0)
		effConc := l.Concurrency
		if qd.Enabled {
			effConc = qd.PerUserMax
		}
		var rules ratelimit.Rules
		var schedName string
		if a.d.RateLimits != nil {
			rules, _, schedName = a.d.RateLimits.ActiveRulesOf(a.d.RateLimits.PolicyOfUser(l.Member.NativeUserID))
		}
		keyIDs := keysByNative[l.Member.NativeUserID]
		customCount := 0
		for _, kid := range keyIDs {
			hasCustomPolicy := a.d.RateLimits != nil && a.d.RateLimits.PolicyOfKey(kid).Policy != nil
			hasCustomQoS := false
			if platform && qd.Enabled {
				kqd := a.qosDetail(l.Member.NativeUserID, l.Member.GatexUserID, kid)
				hasCustomQoS = kqd.QueueID != qd.QueueID || kqd.PerKeyOverridden
			}
			if hasCustomPolicy || hasCustomQoS {
				customCount++
			}
		}
		g := &memberGovernanceSummaryDTO{
			EffectiveConcurrency: effConc,
			ActiveScheduleName:   schedName,
			RequestRules:         toRules(rules.Request),
			TokenRules:           toRules(rules.Token),
			KeyCount:             len(keyIDs),
			CustomRuleKeyCount:   customCount,
		}
		if platform {
			g.QoSEnabled = qd.Enabled
			g.QueueCode = qd.QueueCode
			g.QueueName = qd.QueueName
			g.QueueSource = qd.QueueSource
			g.PerUserMax = qd.PerUserMax
			g.PerKeyMax = qd.PerKeyMax
			g.IsVIP = qd.IsVIP
		}
		d.Governance = g
		out[i] = d
	}
	return out
}

// ownLimits serves GET /api/v1/gatex/team/me/limits (desensitized member view).
func (a *API) ownLimits(c *gin.Context) {
	ctx := c.Request.Context()
	actor := scopeOf(c).Actor
	l, err := a.d.Team.GetOwnLimits(ctx, actor)
	if err != nil {
		fail(c, err, nil)
		return
	}
	qd := a.qosDetail(l.Member.NativeUserID, l.Member.GatexUserID, 0)
	effConc := l.Concurrency
	if qd.Enabled {
		effConc = qd.PerUserMax
	}
	baseRPMUsed, baseRPMUnavailable := a.readBaseRPM(ctx, l.Member.NativeUserID, l.RPMLimit)

	out := myLimitsDTO{
		EffectiveConcurrency: effConc,
		BaseRPM:              l.RPMLimit,
		BaseRPMUsed:          baseRPMUsed,
		BaseRPMUnavailable:   baseRPMUnavailable,
		RequestUsage:         []rateUsageDTO{},
		TokenUsage:           []rateUsageDTO{},
		Keys:                 []myKeyLimitSummaryDTO{},
	}

	var memberRules ratelimit.Rules
	var memberSched string
	if a.d.RateLimits != nil {
		memberRules, _, memberSched = a.d.RateLimits.ActiveRulesOf(a.d.RateLimits.PolicyOfUser(l.Member.NativeUserID))
		out.ActiveScheduleName = memberSched
		if ev, err := a.d.RateLimits.Effective(ctx, ratelimit.TargetMember, l.Member.ID); err == nil && ev.Member != nil {
			out.RequestUsage = toRateUsage(ev.Member.Request)
			out.TokenUsage = toRateUsage(ev.Member.Token)
			out.UsageUnavailable = ev.Member.UsageUnavailable
			if s := activeScheduleNameOf(ev.Member); s != "" {
				out.ActiveScheduleName = s
			}
		} else if !memberRules.Empty() {
			out.UsageUnavailable = true
		}
	}

	keyIDs, err := a.d.Team.ListOwnKeyIDs(ctx, actor)
	if err != nil {
		fail(c, err, nil)
		return
	}
	out.Keys = make([]myKeyLimitSummaryDTO, 0, len(keyIDs))
	memberReqRules := append([]ratelimit.Rule(nil), memberRules.Request...)
	if l.RPMLimit > 0 {
		memberReqRules = append(memberReqRules, ratelimit.Rule{Limit: int64(l.RPMLimit), WindowSeconds: 60})
	}
	for _, kid := range keyIDs {
		kqd := a.qosDetail(l.Member.NativeUserID, l.Member.GatexUserID, kid)
		keyConc := l.Concurrency
		if kqd.Enabled {
			keyConc = effectiveKeyConcurrency(kqd.PerKeyMax, kqd.PerUserMax)
		}
		var keyRules ratelimit.Rules
		var keySched string
		hasCustomRate := false
		if a.d.RateLimits != nil {
			ke := a.d.RateLimits.PolicyOfKey(kid)
			if ke.Policy != nil {
				hasCustomRate = true
				keyRules, _, keySched = a.d.RateLimits.ActiveRulesOf(ke)
			}
		}
		sched := memberSched
		if keySched != "" {
			sched = keySched
		}
		out.Keys = append(out.Keys, myKeyLimitSummaryDTO{
			APIKeyID:             kid,
			EffectiveConcurrency: keyConc,
			HasCustomRate:        hasCustomRate,
			ActiveScheduleName:   sched,
			RequestRules:         mergeStaticRules(keyRules.Request, memberReqRules),
			TokenRules:           mergeStaticRules(keyRules.Token, memberRules.Token),
		})
	}
	response.Success(c, out)
}

// ownKeyLimits serves GET /api/v1/gatex/team/me/keys/:id/limits (owner-only, desensitized).
func (a *API) ownKeyLimits(c *gin.Context) {
	keyID, ok := pathID(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	actor := scopeOf(c).Actor
	k, err := a.d.Team.GetKeyForOwner(ctx, actor, keyID)
	if err != nil {
		fail(c, err, nil)
		return
	}
	l, err := a.d.Team.GetOwnLimits(ctx, actor)
	if err != nil {
		fail(c, err, nil)
		return
	}
	qd := a.qosDetail(k.NativeUserID, k.GatexUserID, k.ID)
	effConc, memberConc := l.Concurrency, l.Concurrency
	if qd.Enabled {
		effConc = effectiveKeyConcurrency(qd.PerKeyMax, qd.PerUserMax)
		memberConc = qd.PerUserMax
	}
	baseRPMUsed, baseRPMUnavailable := a.readBaseRPM(ctx, k.NativeUserID, l.RPMLimit)

	out := myKeyLimitsDetailDTO{
		APIKeyID:             k.ID,
		Name:                 k.Name,
		MaskedKey:            k.MaskedKey,
		Status:               k.Status,
		Quota:                k.Quota,
		QuotaUsed:            k.QuotaUsed,
		RateLimit5h:          k.RateLimit5h,
		RateLimit1d:          k.RateLimit1d,
		RateLimit7d:          k.RateLimit7d,
		Usage5h:              k.Usage5h,
		Usage1d:              k.Usage1d,
		Usage7d:              k.Usage7d,
		EffectiveConcurrency: effConc,
		MemberConcurrency:    memberConc,
		BaseRPM:              l.RPMLimit,
		BaseRPMUsed:          baseRPMUsed,
		BaseRPMUnavailable:   baseRPMUnavailable,
	}
	if a.d.RateLimits != nil {
		if ev, err := a.d.RateLimits.Effective(ctx, ratelimit.TargetAPIKey, k.ID); err == nil {
			out.KeyWindows = toDesensitizedWindow(ev.APIKey)
			out.AccountWindows = toDesensitizedWindow(ev.Member)
			if s := activeScheduleNameOf(ev.APIKey); s != "" {
				out.ActiveScheduleName = s
			} else if s := activeScheduleNameOf(ev.Member); s != "" {
				out.ActiveScheduleName = s
			}
		}
	}
	response.Success(c, out)
}

// adminKeyGovernance serves GET /api/v1/gatex/team/keys/:id/governance (scoped admin; queue_params platform-only).
func (a *API) adminKeyGovernance(c *gin.Context) {
	keyID, ok := pathID(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	sc := scopeOf(c)
	k, err := a.d.Team.GetKeyForAdmin(ctx, sc.Actor, keyID)
	if err != nil {
		fail(c, err, nil)
		return
	}
	limitsByNative, err := a.d.Team.NativeLimitsByIDs(ctx, []int64{k.NativeUserID})
	if err != nil {
		fail(c, err, nil)
		return
	}
	lim := limitsByNative[k.NativeUserID]
	baseRPMUsed, baseRPMUnavailable := a.readBaseRPM(ctx, k.NativeUserID, lim.RPMLimit)

	var apiKeyRate, memberRate *rateSubjectDTO
	if a.d.RateLimits != nil {
		if ev, err := a.d.RateLimits.Effective(ctx, ratelimit.TargetAPIKey, k.ID); err == nil {
			apiKeyRate = a.toRateSubject(ev.APIKey)
			memberRate = a.toRateSubject(ev.Member)
		}
	}
	qd := a.qosDetail(k.NativeUserID, k.GatexUserID, k.ID)
	effConc, accountConc := lim.Concurrency, lim.Concurrency
	if qd.Enabled {
		effConc = effectiveKeyConcurrency(qd.PerKeyMax, qd.PerUserMax)
		accountConc = qd.PerUserMax
	}
	var qosDTO *adminKeyQoSGovernanceDTO
	if sc.Platform {
		q := toAdminQoSGovernance(qd, true)
		qosDTO = &q
	}
	response.Success(c, adminKeyGovernanceDTO{
		Key:                  toKey(*k),
		EffectiveConcurrency: effConc,
		AccountConcurrency:   accountConc,
		MemberConcurrency:    lim.Concurrency,
		BaseRPM:              lim.RPMLimit,
		BaseRPMUsed:          baseRPMUsed,
		BaseRPMUnavailable:   baseRPMUnavailable,
		APIKeyRate:           apiKeyRate,
		MemberRate:           memberRate,
		QoS:                  qosDTO,
	})
}

// adminMemberGovernance serves GET /api/v1/gatex/team/members/:id/governance (scoped admin; QoS platform-only).
func (a *API) adminMemberGovernance(c *gin.Context) {
	memberID, ok := pathID(c, "id")
	if !ok {
		return
	}
	ctx := c.Request.Context()
	sc := scopeOf(c)
	l, err := a.d.Team.GetMemberLimits(ctx, sc.Actor, memberID)
	if err != nil {
		fail(c, err, nil)
		return
	}
	baseRPMUsed, baseRPMUnavailable := a.readBaseRPM(ctx, l.Member.NativeUserID, l.RPMLimit)
	var rate *rateSubjectDTO
	if a.d.RateLimits != nil {
		if ev, err := a.d.RateLimits.Effective(ctx, ratelimit.TargetMember, l.Member.ID); err == nil {
			rate = a.toRateSubject(ev.Member)
		}
	}
	memberQD := a.qosDetail(l.Member.NativeUserID, l.Member.GatexUserID, 0)
	memberEffConc := l.Concurrency
	if memberQD.Enabled {
		memberEffConc = memberQD.PerUserMax
	}
	keys, err := a.d.Team.ListMemberKeysScoped(ctx, sc.Actor, memberID)
	if err != nil {
		fail(c, err, nil)
		return
	}
	keySummaries := make([]adminMemberKeySummaryDTO, 0, len(keys))
	for _, k := range keys {
		var customPolicyName string
		hasCustomPolicy := false
		if a.d.RateLimits != nil {
			if ke := a.d.RateLimits.PolicyOfKey(k.ID); ke.Policy != nil {
				hasCustomPolicy = true
				customPolicyName = ke.Policy.Name
			}
		}
		kqd := a.qosDetail(k.NativeUserID, k.GatexUserID, k.ID)
		keyEffConc := l.Concurrency
		if memberQD.Enabled {
			keyEffConc = effectiveKeyConcurrency(kqd.PerKeyMax, kqd.PerUserMax)
		}
		ks := adminMemberKeySummaryDTO{
			ID:                   k.ID,
			Name:                 k.Name,
			MaskedKey:            k.MaskedKey,
			Status:               k.Status,
			EffectiveConcurrency: keyEffConc,
			HasCustomPolicy:      hasCustomPolicy,
			CustomPolicyName:     customPolicyName,
		}
		if sc.Platform {
			ks.HasCustomQueue = memberQD.Enabled && kqd.QueueID != memberQD.QueueID
			ks.QueueName = kqd.QueueName
			ks.PerKeyMax = kqd.PerKeyMax
			ks.PerKeyOverridden = kqd.PerKeyOverridden
			ks.PerUserMax = kqd.PerUserMax
			ks.IsVIP = kqd.IsVIP
		}
		keySummaries = append(keySummaries, ks)
	}
	var qosDTO *adminKeyQoSGovernanceDTO
	if sc.Platform {
		q := toAdminQoSGovernance(memberQD, true)
		qosDTO = &q
	}
	response.Success(c, adminMemberGovernanceDTO{
		Member:               a.memberLimitsRow(*l),
		EffectiveConcurrency: memberEffConc,
		BaseRPM:              l.RPMLimit,
		BaseRPMUsed:          baseRPMUsed,
		BaseRPMUnavailable:   baseRPMUnavailable,
		Rate:                 rate,
		QoS:                  qosDTO,
		Keys:                 keySummaries,
	})
}
