package main

// bench 子命令：用真实清洗词表构建离线引擎，测「构建开销 + 单次 Evaluate 吞吐 +
// 延迟分布」，并给出验收门禁结论。
//
// 产物：<work>/bench.json、<work>/bench.md

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

const (
	// benchTextBytes 是压测文本的固定长度：2 KiB，贴近一次网关请求体的典型大小。
	benchTextBytes = 2048
	// benchLatencySamples 是延迟分布采样的调用次数。
	benchLatencySamples = 2000
	// 验收门禁：构建 < 2s，单次 Evaluate 均值 < 500µs。
	benchGateBuildMS = 2000
	benchGateUSPerOp = 500.0

	// 等待其它实现线产出的中间文件：每 15s 探一次，最多 12 分钟。
	artifactWaitTimeout  = 12 * time.Minute
	artifactPollInterval = 15 * time.Second
)

// waitForArtifact 阻塞等待一个非空文件出现。clean / corpus 由其它实现线并行产出，
// 本工具不假设它们已经就绪。
func waitForArtifact(path string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if st, err := os.Stat(path); err == nil && st.Size() > 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("等待超时（%s）：%s 仍不存在或为空", timeout, path)
		}
		fmt.Fprintf(os.Stderr, "lexicon-tool: 等待 %s …（每 %s 重试，最多 %s）\n",
			path, artifactPollInterval, timeout)
		time.Sleep(artifactPollInterval)
	}
}

// ---------------------------------------------------------------------------
// 报告结构
// ---------------------------------------------------------------------------

type benchBuildMetrics struct {
	LoadedRules        int     `json:"loaded_rules"`
	ACNodes            int     `json:"ac_nodes"`
	CompileBuildMS     int64   `json:"compile_build_ms"`
	RSSBeforeMB        float64 `json:"rss_before_mb"`
	RSSAfterMB         float64 `json:"rss_after_mb"`
	RSSDeltaMB         float64 `json:"rss_delta_mb"`
	HeapAllocBeforeMB  float64 `json:"heap_alloc_before_mb"`
	HeapAllocAfterMB   float64 `json:"heap_alloc_after_mb"`
	HeapAllocDeltaMB   float64 `json:"heap_alloc_delta_mb"`
	HeapSysBeforeMB    float64 `json:"heap_sys_before_mb"`
	HeapSysAfterMB     float64 `json:"heap_sys_after_mb"`
	TotalAllocBeforeMB float64 `json:"total_alloc_before_mb"`
	TotalAllocAfterMB  float64 `json:"total_alloc_after_mb"`
	TotalAllocDeltaMB  float64 `json:"total_alloc_delta_mb"`
}

type benchEvalMetrics struct {
	TextBytes   int     `json:"text_bytes"`
	Mode        string  `json:"mode"`
	Iterations  int64   `json:"iterations"`
	NsPerOp     float64 `json:"ns_per_op"`
	USPerOp     float64 `json:"us_per_op"`
	AllocsPerOp float64 `json:"allocs_per_op"`
	BytesPerOp  float64 `json:"bytes_per_op"`
}

type benchLatencyMetrics struct {
	Samples      int     `json:"samples"`
	P50US        float64 `json:"p50_us"`
	P95US        float64 `json:"p95_us"`
	P99US        float64 `json:"p99_us"`
	MaxUS        float64 `json:"max_us"`
	MeanUS       float64 `json:"mean_us"`
	EngineMeanUS float64 `json:"engine_mean_us"`
}

type benchGate struct {
	BuildMSLimit int64   `json:"build_ms_limit"`
	USPerOpLimit float64 `json:"us_per_op_limit"`
	BuildPass    bool    `json:"build_pass"`
	EvalPass     bool    `json:"eval_pass"`
	Pass         bool    `json:"pass"`
	Verdict      string  `json:"verdict"`
}

type benchReport struct {
	GeneratedAt string              `json:"generated_at"`
	WorkDir     string              `json:"work_dir"`
	CleanedFile string              `json:"cleaned_file"`
	Build       benchBuildMetrics   `json:"build"`
	Evaluate    benchEvalMetrics    `json:"evaluate"`
	Latency     benchLatencyMetrics `json:"latency"`
	Gate        benchGate           `json:"gate"`
	Notes       []string            `json:"notes,omitempty"`
}

// ---------------------------------------------------------------------------
// 入口
// ---------------------------------------------------------------------------

func runBench(opt *options) error {
	cleaned := cleanedPath(opt.work)
	if err := waitForArtifact(cleaned, artifactWaitTimeout); err != nil {
		return err
	}
	rows, err := loadCleaned(opt.work)
	if err != nil {
		return err
	}
	rules := toGuardRules(rows)

	var notes []string

	// 构建前基线：先 GC 一次，让 HeapAlloc 反映稳态而不是上一阶段的垃圾。
	runtime.GC()
	rssBefore, rssErr := benchRSSKiB()
	if rssErr != nil {
		notes = append(notes, "RSS 读取失败（ps 不可用），RSS 相关字段为 0："+rssErr.Error())
	}
	var msBefore runtime.MemStats
	runtime.ReadMemStats(&msBefore)

	eng := newOfflineEngine(rules, nil, false)

	var msAfter runtime.MemStats
	runtime.ReadMemStats(&msAfter)
	rssAfter, rssErr2 := benchRSSKiB()
	if rssErr2 != nil && rssErr == nil {
		notes = append(notes, "构建后 RSS 读取失败："+rssErr2.Error())
	}

	build := benchBuildMetrics{
		LoadedRules:        len(rows),
		ACNodes:            eng.set.ACNodes,
		CompileBuildMS:     eng.BuildMS,
		RSSBeforeMB:        kibToMB(rssBefore),
		RSSAfterMB:         kibToMB(rssAfter),
		RSSDeltaMB:         kibToMB(rssAfter - rssBefore),
		HeapAllocBeforeMB:  bytesToMB(msBefore.HeapAlloc),
		HeapAllocAfterMB:   bytesToMB(msAfter.HeapAlloc),
		HeapAllocDeltaMB:   bytesToMB(msAfter.HeapAlloc) - bytesToMB(msBefore.HeapAlloc),
		HeapSysBeforeMB:    bytesToMB(msBefore.HeapSys),
		HeapSysAfterMB:     bytesToMB(msAfter.HeapSys),
		TotalAllocBeforeMB: bytesToMB(msBefore.TotalAlloc),
		TotalAllocAfterMB:  bytesToMB(msAfter.TotalAlloc),
		TotalAllocDeltaMB:  bytesToMB(msAfter.TotalAlloc) - bytesToMB(msBefore.TotalAlloc),
	}

	text := buildBenchText()

	eval, err := benchEvaluate(eng, text, opt.iter)
	if err != nil {
		return err
	}

	latency, err := benchLatency(eng, text)
	if err != nil {
		return err
	}

	gate := benchGate{
		BuildMSLimit: benchGateBuildMS,
		USPerOpLimit: benchGateUSPerOp,
	}
	gate.BuildPass = build.CompileBuildMS < benchGateBuildMS
	gate.EvalPass = eval.USPerOp < benchGateUSPerOp
	gate.Pass = gate.BuildPass && gate.EvalPass
	if gate.Pass {
		gate.Verdict = "PASS"
	} else {
		gate.Verdict = "FAIL"
	}

	rep := benchReport{
		GeneratedAt: time.Now().Format(time.RFC3339),
		WorkDir:     opt.work,
		CleanedFile: cleaned,
		Build:       build,
		Evaluate:    eval,
		Latency:     latency,
		Gate:        gate,
		Notes:       notes,
	}

	jsonPath := filepath.Join(opt.work, "bench.json")
	if err := benchWriteJSONFile(jsonPath, rep); err != nil {
		return err
	}
	mdPath := filepath.Join(opt.work, "bench.md")
	if err := os.WriteFile(mdPath, []byte(renderBenchMD(rep)), 0o644); err != nil {
		return fmt.Errorf("写 bench.md 失败: %w", err)
	}

	fmt.Print(renderBenchMD(rep))
	fmt.Printf("\n产物：%s\n      %s\n", jsonPath, mdPath)
	return nil
}

// ---------------------------------------------------------------------------
// 压测文本：真实代码片段 + 中文业务散文，补齐/裁剪到恰好 2048 字节
// ---------------------------------------------------------------------------

const benchCodeBlock = `// settleOrder 结算订单：按团队余额划转，失败回滚。
func (s *settleService) settleOrder(ctx context.Context, req *SettleRequest) (*SettleReply, error) {
	if req == nil || req.OrderID == "" {
		return nil, fmt.Errorf("settle: empty order id")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := s.repo.LockTeamBalance(ctx, tx, req.TeamID)
	if err != nil {
		return nil, fmt.Errorf("lock balance: %w", err)
	}
	for _, row := range rows {
		if row.Balance < req.Amount {
			return nil, ErrInsufficientBalance
		}
	}
	return &SettleReply{OrderID: req.OrderID, Settled: true}, tx.Commit()
}
`

const benchProseBlock = `网关限流与结算对账说明：当团队余额不足时，订单结算会先冻结额度，
再按投影队列单向收敛到上游账本。若网关在高峰期触发限流，请求会以 429 返回，
客户端应按指数退避重试；对账任务每天凌晨执行一次，把差异写入审计表并告警。
运营同学需要关注三类指标：结算成功率、限流拒绝率、以及余额划转的最终一致性延迟。
`

// buildBenchText 拼出恰好 benchTextBytes 字节的混合文本。
func buildBenchText() string {
	var sb strings.Builder
	for sb.Len() < benchTextBytes {
		sb.WriteString(benchCodeBlock)
		sb.WriteString(benchProseBlock)
	}
	s := sb.String()
	if len(s) > benchTextBytes {
		cut := benchTextBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	if pad := benchTextBytes - len(s); pad > 0 {
		s += strings.Repeat(" ", pad)
	}
	return s
}

// ---------------------------------------------------------------------------
// 吞吐与延迟
// ---------------------------------------------------------------------------

func benchEvaluate(eng *offlineEngine, text string, iter int) (benchEvalMetrics, error) {
	out := benchEvalMetrics{TextBytes: len(text)}

	if iter > 0 {
		// 固定迭代次数：手动循环，报均值。allocs/bytes 用 MemStats 差值折算。
		var m0, m1 runtime.MemStats
		runtime.ReadMemStats(&m0)
		started := time.Now()
		for i := 0; i < iter; i++ {
			if _, err := eng.evaluate(text); err != nil {
				return out, fmt.Errorf("evaluate 失败: %w", err)
			}
		}
		elapsed := time.Since(started)
		runtime.ReadMemStats(&m1)

		n := float64(iter)
		out.Mode = "manual"
		out.Iterations = int64(iter)
		out.NsPerOp = float64(elapsed.Nanoseconds()) / n
		out.AllocsPerOp = float64(m1.Mallocs-m0.Mallocs) / n
		out.BytesPerOp = float64(m1.TotalAlloc-m0.TotalAlloc) / n
		out.USPerOp = out.NsPerOp / 1000
		return out, nil
	}

	res := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := eng.evaluate(text); err != nil {
				b.Fatalf("evaluate 失败: %v", err)
			}
		}
	})
	out.Mode = "testing.Benchmark"
	out.Iterations = int64(res.N)
	out.NsPerOp = float64(res.NsPerOp())
	out.AllocsPerOp = float64(res.AllocsPerOp())
	out.BytesPerOp = float64(res.AllocedBytesPerOp())
	out.USPerOp = out.NsPerOp / 1000
	return out, nil
}

func benchLatency(eng *offlineEngine, text string) (benchLatencyMetrics, error) {
	durs := make([]time.Duration, 0, benchLatencySamples)
	var engineUS int64
	for i := 0; i < benchLatencySamples; i++ {
		t0 := time.Now()
		res, err := eng.evaluate(text)
		if err != nil {
			return benchLatencyMetrics{}, fmt.Errorf("evaluate 失败: %w", err)
		}
		durs = append(durs, time.Since(t0))
		engineUS += res.LatencyUS
	}
	sort.Slice(durs, func(i, j int) bool { return durs[i] < durs[j] })

	var sum time.Duration
	for _, d := range durs {
		sum += d
	}
	return benchLatencyMetrics{
		Samples:      len(durs),
		P50US:        benchPercentileUS(durs, 0.50),
		P95US:        benchPercentileUS(durs, 0.95),
		P99US:        benchPercentileUS(durs, 0.99),
		MaxUS:        float64(durs[len(durs)-1].Nanoseconds()) / 1000,
		MeanUS:       float64(sum.Nanoseconds()) / float64(len(durs)) / 1000,
		EngineMeanUS: float64(engineUS) / float64(len(durs)),
	}, nil
}

func benchPercentileUS(sorted []time.Duration, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(float64(len(sorted)-1) * p)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return float64(sorted[idx].Nanoseconds()) / 1000
}

// ---------------------------------------------------------------------------
// 小工具
// ---------------------------------------------------------------------------

// benchRSSKiB 读进程常驻内存。ps -o rss= 在 macOS 与 Linux 上都以 KiB 为单位。
func benchRSSKiB() (int64, error) {
	out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(os.Getpid())).Output()
	if err != nil {
		return 0, err
	}
	s := strings.TrimSpace(string(out))
	if s == "" {
		return 0, fmt.Errorf("ps 无输出")
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("解析 ps 输出 %q 失败: %w", s, err)
	}
	return v, nil
}

func kibToMB(kib int64) float64 { return float64(kib) / 1024 }

func bytesToMB(b uint64) float64 { return float64(b) / (1024 * 1024) }

func benchWriteJSONFile(path string, v any) error {
	buf, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化 %s 失败: %w", filepath.Base(path), err)
	}
	buf = append(buf, '\n')
	if err := os.WriteFile(path, buf, 0o644); err != nil {
		return fmt.Errorf("写 %s 失败: %w", filepath.Base(path), err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Markdown 渲染
// ---------------------------------------------------------------------------

func renderBenchMD(r benchReport) string {
	var b strings.Builder

	b.WriteString("# lexicon-tool bench — 真实词表引擎性能基准\n\n")
	fmt.Fprintf(&b, "- 生成时间：%s\n", r.GeneratedAt)
	fmt.Fprintf(&b, "- 工作目录：`%s`\n", r.WorkDir)
	fmt.Fprintf(&b, "- 清洗产物：`%s`\n", r.CleanedFile)
	fmt.Fprintf(&b, "- 压测文本：%d 字节（Go 代码片段 + 中文业务散文，混合中英）\n\n", r.Evaluate.TextBytes)

	b.WriteString("## 1. 构建指标\n\n")
	b.WriteString("| 指标 | 值 |\n|---|---|\n")
	fmt.Fprintf(&b, "| loaded_rules | %d |\n", r.Build.LoadedRules)
	fmt.Fprintf(&b, "| ac_nodes | %d |\n", r.Build.ACNodes)
	fmt.Fprintf(&b, "| compile_build_ms | %d |\n", r.Build.CompileBuildMS)
	fmt.Fprintf(&b, "| RSS 构建前 | %.1f MB |\n", r.Build.RSSBeforeMB)
	fmt.Fprintf(&b, "| RSS 构建后 | %.1f MB |\n", r.Build.RSSAfterMB)
	fmt.Fprintf(&b, "| RSS 增量 | %.1f MB |\n", r.Build.RSSDeltaMB)
	fmt.Fprintf(&b, "| HeapAlloc 构建前 | %.1f MB |\n", r.Build.HeapAllocBeforeMB)
	fmt.Fprintf(&b, "| HeapAlloc 构建后 | %.1f MB |\n", r.Build.HeapAllocAfterMB)
	fmt.Fprintf(&b, "| HeapAlloc 增量 | %.1f MB |\n", r.Build.HeapAllocDeltaMB)
	fmt.Fprintf(&b, "| HeapSys 构建前 → 后 | %.1f → %.1f MB |\n", r.Build.HeapSysBeforeMB, r.Build.HeapSysAfterMB)
	fmt.Fprintf(&b, "| TotalAlloc 构建前 → 后 | %.1f → %.1f MB |\n", r.Build.TotalAllocBeforeMB, r.Build.TotalAllocAfterMB)
	fmt.Fprintf(&b, "| TotalAlloc 增量 | %.1f MB |\n\n", r.Build.TotalAllocDeltaMB)

	b.WriteString("## 2. Evaluate 吞吐\n\n")
	b.WriteString("| 指标 | 值 |\n|---|---|\n")
	fmt.Fprintf(&b, "| 测量方式 | %s |\n", r.Evaluate.Mode)
	fmt.Fprintf(&b, "| 迭代次数 | %d |\n", r.Evaluate.Iterations)
	fmt.Fprintf(&b, "| ns/op | %.0f |\n", r.Evaluate.NsPerOp)
	fmt.Fprintf(&b, "| µs/op | %.1f |\n", r.Evaluate.USPerOp)
	fmt.Fprintf(&b, "| allocs/op | %.0f |\n", r.Evaluate.AllocsPerOp)
	fmt.Fprintf(&b, "| B/op | %.0f |\n\n", r.Evaluate.BytesPerOp)

	b.WriteString("## 3. 延迟分布\n\n")
	fmt.Fprintf(&b, "同一段 2 KiB 文本顺序调用 %d 次。\n\n", r.Latency.Samples)
	b.WriteString("| 分位 | µs |\n|---|---|\n")
	fmt.Fprintf(&b, "| p50 | %.1f |\n", r.Latency.P50US)
	fmt.Fprintf(&b, "| p95 | %.1f |\n", r.Latency.P95US)
	fmt.Fprintf(&b, "| p99 | %.1f |\n", r.Latency.P99US)
	fmt.Fprintf(&b, "| max | %.1f |\n", r.Latency.MaxUS)
	fmt.Fprintf(&b, "| mean（墙钟） | %.1f |\n", r.Latency.MeanUS)
	fmt.Fprintf(&b, "| mean（引擎自报 LatencyUS，交叉校验） | %.1f |\n\n", r.Latency.EngineMeanUS)

	b.WriteString("## 4. 验收门禁\n\n")
	b.WriteString("| 门禁 | 阈值 | 实测 | 结论 |\n|---|---|---|---|\n")
	fmt.Fprintf(&b, "| compile_build_ms | < %d | %d | %s |\n",
		r.Gate.BuildMSLimit, r.Build.CompileBuildMS, benchPassWord(r.Gate.BuildPass))
	fmt.Fprintf(&b, "| mean Evaluate | < %.0f µs/op | %.1f µs/op | %s |\n\n",
		r.Gate.USPerOpLimit, r.Evaluate.USPerOp, benchPassWord(r.Gate.EvalPass))
	fmt.Fprintf(&b, "**总体结论：%s**\n", r.Gate.Verdict)

	if len(r.Notes) > 0 {
		b.WriteString("\n## 备注\n\n")
		for _, n := range r.Notes {
			fmt.Fprintf(&b, "- %s\n", n)
		}
	}
	return b.String()
}

func benchPassWord(ok bool) string {
	if ok {
		return "PASS"
	}
	return "FAIL"
}
