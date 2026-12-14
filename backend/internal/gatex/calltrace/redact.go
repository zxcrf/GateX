package calltrace

import (
	"encoding/json"
	"fmt"
	"strings"
)

// RedactForTeamAdmin returns a deep-copied TraceRecord with upstream provider
// account names, candidate comparison tables, and composite routing topology
// stripped so team admins can troubleshoot without seeing platform internals.
func RedactForTeamAdmin(src *TraceRecord) *TraceRecord {
	if src == nil {
		return nil
	}
	raw, err := json.Marshal(src)
	if err != nil {
		return nil
	}
	var dst TraceRecord
	if err := json.Unmarshal(raw, &dst); err != nil {
		return nil
	}

	aliases := make(map[string]string)
	nextIdx := 1
	maskAccount := func(name string) string {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			return ""
		}
		if alias, ok := aliases[trimmed]; ok {
			return alias
		}
		alias := fmt.Sprintf("上游节点 #%d", nextIdx)
		nextIdx++
		aliases[trimmed] = alias
		return alias
	}

	// Pre-register all real account names so summary/detail text can also be scrubbed.
	if dst.Stage4 != nil {
		for i := range dst.Stage4.Rounds {
			for j := range dst.Stage4.Rounds[i].Candidates {
				maskAccount(dst.Stage4.Rounds[i].Candidates[j].AccountName)
			}
		}
	}
	if dst.Stage5 != nil {
		for i := range dst.Stage5.Attempts {
			maskAccount(dst.Stage5.Attempts[i].AccountName)
		}
	}

	scrubText := func(s string) string {
		for realName, alias := range aliases {
			if realName != "" {
				s = strings.ReplaceAll(s, realName, alias)
			}
		}
		return s
	}

	// Stage 1: hide channel IDs and composite routing topology details.
	if dst.Stage1 != nil {
		dst.Stage1.ChannelID = 0
		dst.Stage1.Summary = scrubText(dst.Stage1.Summary)
		if dst.Stage1.CompositeMatched {
			dst.Stage1.CompositeDetail = "复合路由已命中（拓扑细节对团队管理员隐藏）"
			dst.Stage1.TargetPlatform = ""
			dst.Stage1.Endpoint = ""
			dst.Stage1.CompositeSource = ""
			dst.Stage1.UpstreamModel = ""
			if dst.Stage1.Tone != "err" {
				if dst.Stage1.ChannelMapped && strings.TrimSpace(dst.Stage1.MappedModel) != "" {
					dst.Stage1.Summary = "渠道映射 → " + dst.Stage1.MappedModel + " · 复合路由已命中"
				} else {
					dst.Stage1.Summary = "复合路由已命中"
				}
			}
		}
	}

	// Stage 4: remove candidate comparison rows, scrub summary/labels, keep count & pipeline.
	if dst.Stage4 != nil {
		dst.Stage4.Summary = scrubText(dst.Stage4.Summary)
		for i := range dst.Stage4.Rounds {
			r := &dst.Stage4.Rounds[i]
			r.Label = scrubText(r.Label)
			if r.CandidateCount == 0 {
				r.CandidateCount = len(r.Candidates)
			}
			r.Candidates = nil
			for j := range r.Pipeline {
				r.Pipeline[j].Val = scrubText(r.Pipeline[j].Val)
			}
		}
	}

	// Stage 5: mask account names/IDs/endpoints and composite upstream mappings.
	if dst.Stage5 != nil {
		dst.Stage5.Summary = scrubText(dst.Stage5.Summary)
		for i := range dst.Stage5.Attempts {
			a := &dst.Stage5.Attempts[i]
			a.AccountID = 0
			a.AccountName = maskAccount(a.AccountName)
			a.DecisionDetail = scrubText(a.DecisionDetail)
			a.Banner = scrubText(a.Banner)
			if strings.TrimSpace(a.Endpoint) != "" {
				a.Endpoint = "已隐藏"
			}
			if dst.Stage1 != nil && dst.Stage1.CompositeMatched && strings.TrimSpace(a.UpstreamModel) != "" &&
				a.UpstreamModel != dst.RequestedModel && a.UpstreamModel != dst.Stage1.MappedModel {
				a.UpstreamModel = "已隐藏"
			}
		}
	}

	dst.ShortCircuit = scrubText(dst.ShortCircuit)

	return &dst
}
