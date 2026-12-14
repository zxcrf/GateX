package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/securityaudit"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func extractGatexCallTraceRequestID(c *gin.Context) string {
	if c == nil {
		return ""
	}
	if c.Request != nil {
		if id, ok := c.Request.Context().Value(ctxkey.ClientRequestID).(string); ok && strings.TrimSpace(id) != "" {
			return strings.TrimSpace(id)
		}
		if id, ok := c.Request.Context().Value(ctxkey.RequestID).(string); ok && strings.TrimSpace(id) != "" {
			return strings.TrimSpace(id)
		}
	}
	if c.Writer != nil {
		if id := strings.TrimSpace(c.Writer.Header().Get("X-Request-Id")); id != "" {
			return id
		}
	}
	return strings.TrimSpace(c.GetString("request_id"))
}

func attachGatexCallTrace(c *gin.Context, userID, apiKeyID int64, groupID *int64) (*service.GatexCallTraceCollector, func()) {
	if c == nil || c.Request == nil {
		return nil, func() {}
	}
	reqID := extractGatexCallTraceRequestID(c)
	ctx, col := service.WithGatexCallTrace(c.Request.Context(), reqID, userID, apiKeyID, groupID)
	if col == nil {
		return nil, func() {}
	}
	c.Request = c.Request.WithContext(ctx)
	return col, func() {
		status := 0
		if c.Writer != nil {
			status = c.Writer.Status()
		}
		if failoverClientGone(c) && (status == 0 || (status == http.StatusOK && c.Writer != nil && c.Writer.Size() <= 0)) {
			status = 499
		}
		col.FinalizeAndFlush(status)
	}
}

func nonEmptyStr(s, fallback string) string {
	if strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s)
	}
	return fallback
}

func recordGatexStage1(
	col *service.GatexCallTraceCollector,
	c *gin.Context,
	apiKey *service.APIKey,
	reqModel string,
	channelMapping service.ChannelMappingResult,
	endpoint string,
	durationMs int64,
	rejectReason string,
) {
	if col == nil {
		return
	}
	var ctx context.Context
	if c != nil && c.Request != nil {
		ctx = c.Request.Context()
	}
	targetPlatform, _ := service.ResolvedTargetPlatformFromContext(ctx)
	upstreamModel, _ := service.ResolvedUpstreamModelFromContext(ctx)
	compSource, _ := service.CompositeRouteSourceFromContext(ctx)
	isComposite := (apiKey != nil && apiKey.Group != nil && apiKey.Group.Platform == service.PlatformComposite) || targetPlatform != ""

	compDetail := "非复合路由分组"
	if isComposite {
		compDetail = fmt.Sprintf("目标平台: %s · 上游模型: %s (来源: %s)",
			nonEmptyStr(targetPlatform, "-"),
			nonEmptyStr(upstreamModel, reqModel),
			nonEmptyStr(compSource, "模型探测"),
		)
	}

	allowlist := "未开启限制"
	if apiKey != nil && apiKey.Group != nil && apiKey.Group.ModelAllowlistEnabled() {
		if apiKey.Group.ModelAllowlist.Allows(reqModel) {
			allowlist = "已通过白名单"
		} else {
			allowlist = "白名单拦截"
		}
	}

	tone := "ok"
	summary := "入口解析直通"
	if channelMapping.Mapped && isComposite {
		summary = fmt.Sprintf("渠道映射 → %s · 复合平台(%s)", channelMapping.MappedModel, nonEmptyStr(targetPlatform, "-"))
	} else if channelMapping.Mapped {
		summary = fmt.Sprintf("渠道映射 → %s", channelMapping.MappedModel)
	} else if isComposite {
		summary = fmt.Sprintf("复合路由 → %s", nonEmptyStr(targetPlatform, "-"))
	}
	if rejectReason != "" {
		tone = "err"
		summary = rejectReason
		col.SetShortCircuit("Stage 1 入口校验拦截: " + rejectReason)
	}

	col.SetStage1(&service.GatexTraceStage1{
		DurationMs:       durationMs,
		Tone:             tone,
		Summary:          summary,
		RequestedModel:   reqModel,
		ChannelMapped:    channelMapping.Mapped,
		ChannelID:        channelMapping.ChannelID,
		MappedModel:      channelMapping.MappedModel,
		BillingSource:    nonEmptyStr(channelMapping.BillingModelSource, "requested"),
		CompositeMatched: isComposite,
		CompositeSource:  compSource,
		TargetPlatform:   targetPlatform,
		UpstreamModel:    upstreamModel,
		Endpoint:         endpoint,
		CompositeDetail:  compDetail,
		AllowlistStatus:  allowlist,
	})
}

func recordGatexStage2Audit(col *service.GatexCallTraceCollector, decision *securityaudit.Decision, durationMs int64) {
	if col == nil {
		return
	}
	if decision == nil {
		col.SetStage2(&service.GatexTraceStage2{
			DurationMs: durationMs,
			Tone:       "ok",
			Summary:    "未启用或跳过安全审核",
			Enabled:    false,
		})
		return
	}

	modMode := "off"
	modAction := "pass"
	modDetail := "未触发内容审核拦截"
	if decision.Legacy != nil {
		modMode = "legacy"
		modAction = nonEmptyStr(decision.Legacy.Action, "pass")
		modDetail = nonEmptyStr(decision.Legacy.Message, modDetail)
		if decision.Legacy.Blocked {
			modAction = "block"
		} else if decision.Legacy.Flagged {
			modAction = "flag"
		}
	}

	pgMode := "off"
	pgDecision := "allow"
	pgDetail := "未启用提示词审计"
	if decision.Prompt != nil {
		pgMode = "prompt_guard"
		pgDecision = nonEmptyStr(string(decision.Prompt.Kind), "allow")
		if decision.Prompt.Result != nil {
			pgDetail = fmt.Sprintf("决策=%s · 风险=%s · 动作=%s",
				decision.Prompt.Result.Decision,
				decision.Prompt.Result.RiskLevel,
				decision.Prompt.Result.Action,
			)
			if len(decision.Prompt.Result.MatchedScanners) > 0 {
				pgDetail += " · 命中: " + strings.Join(decision.Prompt.Result.MatchedScanners, ",")
			}
		} else if decision.Prompt.ErrorCode != "" {
			pgDetail = "错误码: " + decision.Prompt.ErrorCode
		} else {
			pgDetail = "放行"
		}
	}

	tone := "ok"
	summary := "安全审核放行"
	if !decision.AllowNextStage {
		tone = "err"
		summary = fmt.Sprintf("安全审核拦截 (%s / HTTP %d)", nonEmptyStr(decision.ErrorCode, string(decision.Kind)), decision.HTTPStatus)
		col.SetShortCircuit(summary)
	} else if decision.Kind == securityaudit.DecisionFlag || (decision.Legacy != nil && decision.Legacy.Flagged) {
		tone = "warn"
		summary = "安全审核标记放行 (Flagged)"
	}

	col.SetStage2(&service.GatexTraceStage2{
		DurationMs:          durationMs,
		Tone:                tone,
		Summary:             summary,
		Enabled:             true,
		ModerationMode:      modMode,
		ModerationAction:    modAction,
		ModerationDetail:    modDetail,
		PromptGuardMode:     pgMode,
		PromptGuardDecision: pgDecision,
		PromptGuardDetail:   pgDetail,
	})
}

func recordGatexStage2Cyber(col *service.GatexCallTraceCollector) {
	if col == nil {
		return
	}
	col.UpdateStage2CyberBlocked("命中会话级安全封禁策略，请求被拦截")
}

func recordGatexBillingCheck(col *service.GatexCallTraceCollector, ok bool, err error, label string) {
	if col == nil {
		return
	}
	if ok {
		col.SetBillingCheck(true, label+" 通过")
		return
	}
	detail := label + " 拦截"
	if err != nil {
		detail += ": " + err.Error()
	}
	col.SetBillingCheck(false, detail)
	col.SetShortCircuit("Stage 3 计费拦截: " + detail)
}

func gatexAttemptPoolLabel(c *gin.Context, crossModel bool) string {
	if crossModel {
		return "跨模型备源"
	}
	if c != nil && c.Request != nil {
		ctx := c.Request.Context()
		rc := service.GatexRoutingContextFromContext(ctx)
		if rc.InFallback {
			return "备源池"
		}
		if col := service.GatexCallTraceFromContext(ctx); col != nil {
			if tag := col.LastRoutingPoolTag(); strings.Contains(tag, "备源") || strings.Contains(tag, "溢出") {
				return "备源池"
			}
		}
	}
	return "主源池"
}

func gatexAccountDisplayName(acc *service.Account) string {
	if acc == nil {
		return "-"
	}
	if strings.TrimSpace(acc.Name) != "" {
		return acc.Name
	}
	return "#" + strconv.FormatInt(acc.ID, 10)
}

func gatexCyberPolicyLabel(c *gin.Context) string {
	if mark := service.GetOpsCyberPolicy(c); mark != nil {
		if mark.Message != "" {
			return "cyber_policy: " + mark.Message
		}
		return "cyber_policy"
	}
	return "无"
}

func takeCrossModelBanner(st *gatexCrossModelFallbackState) string {
	if st == nil || st.lastBanner == "" {
		return ""
	}
	b := st.lastBanner
	st.lastBanner = ""
	return b
}

func recordGatexAttemptSuccessWithMetrics(
	col *service.GatexCallTraceCollector,
	c *gin.Context,
	pool string,
	account *service.Account,
	upstreamModel string,
	endpoint string,
	firstTokenMs *int,
	banner string,
	start time.Time,
) {
	if col == nil {
		return
	}
	totalMs := time.Since(start).Milliseconds()
	if totalMs < 0 {
		totalMs = 0
	}
	var ttftPtr, streamPtr *int64
	if firstTokenMs != nil {
		t := int64(*firstTokenMs)
		s := totalMs - t
		if s < 0 {
			s = 0
		}
		ttftPtr = &t
		streamPtr = &s
	}
	var accID int64
	if account != nil {
		accID = account.ID
	}
	col.AddAttempt(service.GatexTraceAttempt{
		Pool:           pool,
		AccountID:      accID,
		AccountName:    gatexAccountDisplayName(account),
		Kind:           "ok",
		HTTPStatus:     "200 OK",
		Banner:         banner,
		UpstreamModel:  nonEmptyStr(upstreamModel, "-"),
		Endpoint:       nonEmptyStr(endpoint, "-"),
		TTFTMs:         ttftPtr,
		StreamMs:       streamPtr,
		TotalMs:        totalMs,
		CyberPolicy:    gatexCyberPolicyLabel(c),
		DecisionTone:   "ok",
		DecisionTitle:  "转发成功",
		DecisionDetail: "上游正常响应并完成用量入账",
	})
}

func recordGatexAttemptSuccess(
	col *service.GatexCallTraceCollector,
	c *gin.Context,
	pool string,
	account *service.Account,
	upstreamModel string,
	endpoint string,
	result *service.OpenAIForwardResult,
	banner string,
	start time.Time,
) {
	var firstTokenMs *int
	if result != nil {
		if strings.TrimSpace(result.UpstreamModel) != "" {
			upstreamModel = strings.TrimSpace(result.UpstreamModel)
		}
		if strings.TrimSpace(result.UpstreamEndpoint) != "" {
			endpoint = strings.TrimSpace(result.UpstreamEndpoint)
		}
		firstTokenMs = result.FirstTokenMs
	}
	recordGatexAttemptSuccessWithMetrics(col, c, pool, account, upstreamModel, endpoint, firstTokenMs, banner, start)
}

func recordGatexForwardAttemptSuccess(
	col *service.GatexCallTraceCollector,
	c *gin.Context,
	pool string,
	account *service.Account,
	upstreamModel string,
	endpoint string,
	result *service.ForwardResult,
	banner string,
	start time.Time,
) {
	var firstTokenMs *int
	if result != nil {
		if strings.TrimSpace(result.UpstreamModel) != "" {
			upstreamModel = strings.TrimSpace(result.UpstreamModel)
		} else if strings.TrimSpace(result.Model) != "" && upstreamModel == "" {
			upstreamModel = strings.TrimSpace(result.Model)
		}
		firstTokenMs = result.FirstTokenMs
	}
	recordGatexAttemptSuccessWithMetrics(col, c, pool, account, upstreamModel, endpoint, firstTokenMs, banner, start)
}

func recordGatexAttemptProfitVeto(
	col *service.GatexCallTraceCollector,
	pool string,
	account *service.Account,
	upstreamModel string,
	endpoint string,
	banner string,
	exhausted bool,
) {
	if col == nil {
		return
	}
	var accID int64
	if account != nil {
		accID = account.ID
	}
	tone := "retry"
	title := "利润终检否决 · 换号"
	detail := "选号后抢槽终检命中分组利润保护，释放槽位并排除该账号重选"
	if exhausted {
		tone = "stop"
		title = "利润终检否决 · 达上限终止"
		detail = "利润终检否决次数达上限，终止请求并返回 503"
		col.SetShortCircuit("Stage 5 利润终检否决次数达上限 (503)")
	}
	col.AddAttempt(service.GatexTraceAttempt{
		Pool:           pool,
		AccountID:      accID,
		AccountName:    gatexAccountDisplayName(account),
		Kind:           "veto",
		HTTPStatus:     "VETO",
		Banner:         banner,
		UpstreamModel:  nonEmptyStr(upstreamModel, "-"),
		Endpoint:       nonEmptyStr(endpoint, "-"),
		TotalMs:        0,
		CyberPolicy:    "无",
		DecisionTone:   tone,
		DecisionTitle:  title,
		DecisionDetail: detail,
	})
}

func recordGatexAttemptFailover(
	col *service.GatexCallTraceCollector,
	c *gin.Context,
	pool string,
	account *service.Account,
	upstreamModel string,
	endpoint string,
	failoverErr *service.UpstreamFailoverError,
	decisionTone string,
	decisionTitle string,
	decisionDetail string,
	banner string,
	start time.Time,
) {
	if col == nil {
		return
	}
	totalMs := time.Since(start).Milliseconds()
	if totalMs < 0 {
		totalMs = 0
	}
	var accID int64
	if account != nil {
		accID = account.ID
	}
	kind := "fail"
	if decisionTone == "cancel" {
		kind = "cancel"
	}
	httpStatus := "ERR"
	if failoverErr != nil && failoverErr.StatusCode > 0 {
		httpStatus = fmt.Sprintf("HTTP %d", failoverErr.StatusCode)
	}
	col.AddAttempt(service.GatexTraceAttempt{
		Pool:           pool,
		AccountID:      accID,
		AccountName:    gatexAccountDisplayName(account),
		Kind:           kind,
		HTTPStatus:     httpStatus,
		Banner:         banner,
		UpstreamModel:  nonEmptyStr(upstreamModel, "-"),
		Endpoint:       nonEmptyStr(endpoint, "-"),
		TotalMs:        totalMs,
		CyberPolicy:    gatexCyberPolicyLabel(c),
		DecisionTone:   decisionTone,
		DecisionTitle:  decisionTitle,
		DecisionDetail: decisionDetail,
	})
	if decisionTone == "stop" || decisionTone == "cancel" {
		col.SetShortCircuit(decisionTitle + ": " + decisionDetail)
	}
}

func recordGatexFailoverStateResult(
	col *service.GatexCallTraceCollector,
	c *gin.Context,
	pool string,
	account *service.Account,
	upstreamModel string,
	endpoint string,
	failoverErr *service.UpstreamFailoverError,
	action FailoverAction,
	switchCount int,
	maxSwitches int,
	banner string,
	start time.Time,
) {
	if col == nil {
		return
	}
	statusCode := 0
	if failoverErr != nil {
		statusCode = failoverErr.StatusCode
	}
	switch action {
	case FailoverContinue:
		recordGatexAttemptFailover(col, c, pool, account, upstreamModel, endpoint, failoverErr,
			"retry",
			fmt.Sprintf("切源重试 (%d/%d)", switchCount, maxSwitches),
			fmt.Sprintf("上游 HTTP %d，加入本请求排除表或按策略重试", statusCode),
			banner, start)
	case FailoverCanceled:
		recordGatexAttemptFailover(col, c, pool, account, upstreamModel, endpoint, failoverErr,
			"cancel",
			"客户端主动断开",
			"下游连接断开，中止后续切换",
			banner, start)
	default:
		recordGatexAttemptFailover(col, c, pool, account, upstreamModel, endpoint, failoverErr,
			"stop",
			"切源次数达上限 · 终止",
			fmt.Sprintf("上游 HTTP %d，可用账号耗尽或已达最大切换次数 %d", statusCode, maxSwitches),
			banner, start)
	}
}

func recordGatexAttemptErrorWithMetrics(
	col *service.GatexCallTraceCollector,
	c *gin.Context,
	pool string,
	account *service.Account,
	upstreamModel string,
	endpoint string,
	err error,
	firstTokenMs *int,
	clientDisconnect bool,
	banner string,
	start time.Time,
) {
	if col == nil {
		return
	}
	totalMs := time.Since(start).Milliseconds()
	if totalMs < 0 {
		totalMs = 0
	}
	var accID int64
	if account != nil {
		accID = account.ID
	}
	var ttftPtr, streamPtr *int64
	if firstTokenMs != nil {
		t := int64(*firstTokenMs)
		s := totalMs - t
		if s < 0 {
			s = 0
		}
		ttftPtr = &t
		streamPtr = &s
	}
	kind := "fail"
	status := "ERR"
	tone := "stop"
	title := "转发终止 (不可重试)"
	detail := "非 failover 错误，直接返回客户端"
	if clientDisconnect {
		kind = "cancel"
		status = "499"
		tone = "cancel"
		title = "客户端主动断开"
		detail = "下游连接断开，中止后续切换"
	} else if err != nil && !errors.Is(err, context.Canceled) {
		detail = err.Error()
	}
	col.AddAttempt(service.GatexTraceAttempt{
		Pool:           pool,
		AccountID:      accID,
		AccountName:    gatexAccountDisplayName(account),
		Kind:           kind,
		HTTPStatus:     status,
		Banner:         banner,
		UpstreamModel:  nonEmptyStr(upstreamModel, "-"),
		Endpoint:       nonEmptyStr(endpoint, "-"),
		TTFTMs:         ttftPtr,
		StreamMs:       streamPtr,
		TotalMs:        totalMs,
		CyberPolicy:    gatexCyberPolicyLabel(c),
		DecisionTone:   tone,
		DecisionTitle:  title,
		DecisionDetail: detail,
	})
	col.SetShortCircuit(title)
}

func recordGatexAttemptError(
	col *service.GatexCallTraceCollector,
	c *gin.Context,
	pool string,
	account *service.Account,
	upstreamModel string,
	endpoint string,
	err error,
	result *service.OpenAIForwardResult,
	clientDisconnect bool,
	banner string,
	start time.Time,
) {
	var firstTokenMs *int
	if result != nil {
		if strings.TrimSpace(result.UpstreamModel) != "" {
			upstreamModel = strings.TrimSpace(result.UpstreamModel)
		}
		if strings.TrimSpace(result.UpstreamEndpoint) != "" {
			endpoint = strings.TrimSpace(result.UpstreamEndpoint)
		}
		firstTokenMs = result.FirstTokenMs
	}
	recordGatexAttemptErrorWithMetrics(col, c, pool, account, upstreamModel, endpoint, err, firstTokenMs, clientDisconnect, banner, start)
}

func recordGatexForwardAttemptError(
	col *service.GatexCallTraceCollector,
	c *gin.Context,
	pool string,
	account *service.Account,
	upstreamModel string,
	endpoint string,
	err error,
	result *service.ForwardResult,
	clientDisconnect bool,
	banner string,
	start time.Time,
) {
	var firstTokenMs *int
	if result != nil {
		if strings.TrimSpace(result.UpstreamModel) != "" {
			upstreamModel = strings.TrimSpace(result.UpstreamModel)
		} else if strings.TrimSpace(result.Model) != "" && upstreamModel == "" {
			upstreamModel = strings.TrimSpace(result.Model)
		}
		firstTokenMs = result.FirstTokenMs
	}
	recordGatexAttemptErrorWithMetrics(col, c, pool, account, upstreamModel, endpoint, err, firstTokenMs, clientDisconnect, banner, start)
}
