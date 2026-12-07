package main

// 本文件实现 import 子命令：把 clean 产出的 cleaned.jsonl 分批灌进
// POST /api/v1/gatex/admin/guard/rules/batch-import，全部成功后发布快照，
// 并在导入前后各读一次 /guard/runtime 做状态断言。
//
// 约束对齐后端实现：
//   - 单批 items 上限 10000（guard.MaxBatchImport，httpapi.MaxGuardBatchImport）；
//   - 单请求 body 上限 8 MiB（httpapi BodyLimit），这里按 7 MiB 主动切分；
//   - 顺序发送、不并发：后端逐行 upsert，发布快照必须看到全部批次。

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	// importMaxBatch 是后端硬上限（guard.MaxBatchImport）。
	importMaxBatch = 10_000
	// importMaxBodyBytes 是主动切分阈值：留 1 MiB 余量给 8 MiB 的 BodyLimit。
	importMaxBodyBytes = 7 << 20
	// importHTTPTimeout 是单请求超时。后端逐行 upsert，一批 5000 条要跑一会儿。
	importHTTPTimeout = 120 * time.Second
	// importMaxSaneBuildMS 是 last_build_ms 的合理上界（10 分钟）。
	importMaxSaneBuildMS = 600_000
	// importReloadTimeout 是等待引擎热更新到新快照的上限。
	importReloadTimeout = 10 * time.Second
	// importReloadPoll 是轮询运行时状态的间隔。
	importReloadPoll = 100 * time.Millisecond

	pathBatchImport = "/api/v1/gatex/admin/guard/rules/batch-import"
	pathPublish     = "/api/v1/gatex/admin/guard/snapshots/publish"
	pathRuntime     = "/api/v1/gatex/admin/guard/runtime"
)

// ---------------------------------------------------------------------------
// 请求体：CleanedRule 去掉 source_file / raw 两个溯源字段
// ---------------------------------------------------------------------------

// importItem 是 batch-import 的 items[] 元素，字段与 guardRuleReq 对齐。
type importItem struct {
	RuleType  string `json:"rule_type"`
	Category  string `json:"category"`
	Name      string `json:"name"`
	Pattern   string `json:"pattern"`
	MatchMode string `json:"match_mode"`
	Action    string `json:"action"`
	DataLevel int16  `json:"data_level"`
	Priority  int16  `json:"priority"`
	Enabled   bool   `json:"enabled"`
	Remark    string `json:"remark"`
}

func toImportItem(r CleanedRule) importItem {
	return importItem{
		RuleType:  r.RuleType,
		Category:  r.Category,
		Name:      r.Name,
		Pattern:   r.Pattern,
		MatchMode: r.MatchMode,
		Action:    r.Action,
		DataLevel: r.DataLevel,
		Priority:  r.Priority,
		Enabled:   r.Enabled,
		Remark:    r.Remark,
	}
}

// importBatch 是一个已序列化好的批次。
type importBatch struct {
	Index int
	Items []importItem
	Body  []byte
}

// marshalItems 生成 {"items":[...]} 请求体。
func marshalItems(items []importItem) ([]byte, error) {
	return json.Marshal(struct {
		Items []importItem `json:"items"`
	}{Items: items})
}

// planBatches 先按条数切，再按字节切：任何一批序列化后超过 7 MiB 就二分重试。
func planBatches(items []importItem, size int) ([]importBatch, error) {
	var out []importBatch
	var add func(chunk []importItem) error
	add = func(chunk []importItem) error {
		if len(chunk) == 0 {
			return nil
		}
		body, err := marshalItems(chunk)
		if err != nil {
			return fmt.Errorf("序列化批次失败: %w", err)
		}
		if len(body) > importMaxBodyBytes {
			if len(chunk) == 1 {
				return fmt.Errorf("单条规则序列化后 %d 字节，超过 %d 字节上限", len(body), importMaxBodyBytes)
			}
			mid := len(chunk) / 2
			if err := add(chunk[:mid]); err != nil {
				return err
			}
			return add(chunk[mid:])
		}
		out = append(out, importBatch{Index: len(out) + 1, Items: chunk, Body: body})
		return nil
	}
	for start := 0; start < len(items); start += size {
		end := start + size
		if end > len(items) {
			end = len(items)
		}
		if err := add(items[start:end]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// HTTP 客户端
// ---------------------------------------------------------------------------

type importClient struct {
	baseURL string
	// jwt 优先：GateX 的 /api/v1/gatex/admin/* 面只认平台管理员 JWT
	// （httpapi AdminScope 要求 auth_method == "jwt"），x-api-key 仅作兜底。
	jwt    string
	apiKey string
	hc     *http.Client
}

func newImportClient(baseURL, jwt, apiKey string) *importClient {
	return &importClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		jwt:     jwt,
		apiKey:  apiKey,
		hc:      &http.Client{Timeout: importHTTPTimeout},
	}
}

func (c *importClient) do(method, path string, body []byte) (int, []byte, error) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, c.baseURL+path, rdr)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	switch {
	case c.jwt != "":
		req.Header.Set("Authorization", "Bearer "+c.jwt)
	case c.apiKey != "":
		req.Header.Set("x-api-key", c.apiKey)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("读取响应失败: %w", err)
	}
	return resp.StatusCode, data, nil
}

// apiEnvelope 是 response.Response 的客户端镜像。
type apiEnvelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

// decodeEnvelope 校验 HTTP 状态与 code，返回 data 原文。
func decodeEnvelope(status int, body []byte) (json.RawMessage, error) {
	var env apiEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("响应不是合法 JSON（HTTP %d）: %s", status, bodySnippet(body))
	}
	if status < 200 || status > 299 {
		msg := fmt.Sprintf("HTTP %d: %s", status, bodySnippet(body))
		if hint := authHint(status, body); hint != "" {
			msg += "\n" + hint
		}
		return nil, errors.New(msg)
	}
	if env.Code != 0 {
		return nil, fmt.Errorf("code=%d message=%q: %s", env.Code, env.Message, bodySnippet(body))
	}
	return env.Data, nil
}

// authHint 把 403 GATEX_JWT_REQUIRED 翻译成可执行的提示。
func authHint(status int, body []byte) string {
	if status != http.StatusForbidden || !bytes.Contains(body, []byte("GATEX_JWT_REQUIRED")) {
		return ""
	}
	return "该端点要求平台管理员 JWT（GateX admin 面拒绝 x-api-key），请用 -jwt 或环境变量 GATEX_ADMIN_JWT 提供"
}

func bodySnippet(b []byte) string {
	const max = 4096
	s := strings.TrimSpace(string(b))
	if len(s) <= max {
		return s
	}
	r := []rune(s)
	if len(r) > max {
		r = r[:max]
	}
	return string(r) + "…(truncated)"
}

// ---------------------------------------------------------------------------
// 响应体
// ---------------------------------------------------------------------------

type batchImportData struct {
	Inserted int `json:"inserted"`
	Updated  int `json:"updated"`
	Total    int `json:"total"`
}

type publishData struct {
	Version   int64  `json:"version"`
	RuleCount int    `json:"rule_count"`
	Checksum  string `json:"checksum"`
	Status    string `json:"status"`
	Note      string `json:"note"`
}

// runtimeStatus 是 guard.RuntimeStatus 的客户端镜像（只取关心的字段）。
type runtimeStatus struct {
	Ready           bool   `json:"ready"`
	Enabled         bool   `json:"enabled"`
	SnapshotVersion int64  `json:"snapshot_version"`
	LoadedRules     int    `json:"loaded_rules"`
	KeywordCount    int    `json:"keyword_count"`
	WhitelistCount  int    `json:"whitelist_count"`
	ACNodes         int    `json:"ac_nodes"`
	LastBuildMS     int64  `json:"last_build_ms"`
	LastError       string `json:"last_error"`
}

// ---------------------------------------------------------------------------
// 产物
// ---------------------------------------------------------------------------

type batchReport struct {
	Index     int   `json:"index"`
	Items     int   `json:"items"`
	Bytes     int   `json:"bytes"`
	Inserted  int   `json:"inserted"`
	Updated   int   `json:"updated"`
	HTTP      int   `json:"http_status"`
	ElapsedMS int64 `json:"elapsed_ms"`
}

type publishReport struct {
	Note      string `json:"note"`
	Version   int64  `json:"version"`
	RuleCount int    `json:"rule_count"`
	Checksum  string `json:"checksum"`
	Status    string `json:"status"`
	HTTP      int    `json:"http_status"`
	ElapsedMS int64  `json:"elapsed_ms"`
}

type assertion struct {
	Name   string `json:"name"`
	Pass   bool   `json:"pass"`
	Detail string `json:"detail"`
}

type importReport struct {
	GeneratedAt   string         `json:"generated_at"`
	DryRun        bool           `json:"dry_run"`
	BaseURL       string         `json:"base_url"`
	Source        string         `json:"source"`
	TotalRules    int            `json:"total_rules"`
	BatchSize     int            `json:"batch_size"`
	BatchCount    int            `json:"batch_count"`
	TotalBytes    int            `json:"total_bytes"`
	Batches       []batchReport  `json:"batches"`
	Publish       *publishReport `json:"publish,omitempty"`
	RuntimeBefore *runtimeStatus `json:"runtime_before,omitempty"`
	RuntimeAfter  *runtimeStatus `json:"runtime_after,omitempty"`
	Assertions    []assertion    `json:"assertions,omitempty"`
	Error         string         `json:"error,omitempty"`
}

// ---------------------------------------------------------------------------
// 主流程
// ---------------------------------------------------------------------------

func runImport(opt *options) error {
	rows, err := loadCleaned(opt.work)
	if err != nil {
		return err
	}
	items := make([]importItem, 0, len(rows))
	for _, r := range rows {
		items = append(items, toImportItem(r))
	}

	size := opt.batch
	if size <= 0 {
		size = 5000
	}
	if size > importMaxBatch {
		fmt.Printf("注意: -batch %d 超过后端上限 %d，按 %d 处理\n", size, importMaxBatch, importMaxBatch)
		size = importMaxBatch
	}

	batches, err := planBatches(items, size)
	if err != nil {
		return err
	}

	rep := &importReport{
		GeneratedAt: time.Now().Format(time.RFC3339),
		DryRun:      opt.dryRun,
		BaseURL:     strings.TrimRight(opt.baseURL, "/"),
		Source:      cleanedPath(opt.work),
		TotalRules:  len(items),
		BatchSize:   size,
		BatchCount:  len(batches),
		Batches:     make([]batchReport, 0, len(batches)),
	}
	totalBytes := 0
	for _, b := range batches {
		totalBytes += len(b.Body)
		rep.Batches = append(rep.Batches, batchReport{Index: b.Index, Items: len(b.Items), Bytes: len(b.Body)})
	}
	rep.TotalBytes = totalBytes

	note := publishNote(opt.src)

	if opt.dryRun {
		printImportPlan(rep, batches, note, authHeader(opt))
		if err := writeImportArtifacts(opt.work, rep); err != nil {
			return err
		}
		return nil
	}

	jwt, apiKey, err := resolveImportAuth(opt)
	if err != nil {
		return err
	}
	cli := newImportClient(opt.baseURL, jwt, apiKey)

	// 1. 导入前运行时状态。
	before, err := fetchRuntime(cli)
	if err != nil {
		rep.Error = err.Error()
		_ = writeImportArtifacts(opt.work, rep)
		return fmt.Errorf("读取导入前运行时状态失败: %w", err)
	}
	rep.RuntimeBefore = before
	printRuntime("runtime before", before)

	// 2. 分批导入。
	started := time.Now()
	for i, b := range batches {
		batchStart := time.Now()
		status, body, err := cli.do(http.MethodPost, pathBatchImport, b.Body)
		elapsed := time.Since(batchStart)
		if err != nil {
			rep.Error = fmt.Sprintf("batch %d/%d: %v", b.Index, len(batches), err)
			_ = writeImportArtifacts(opt.work, rep)
			return fmt.Errorf("batch %d/%d 请求失败: %w", b.Index, len(batches), err)
		}
		data, err := decodeEnvelope(status, body)
		if err != nil {
			rep.Error = fmt.Sprintf("batch %d/%d: %v", b.Index, len(batches), err)
			_ = writeImportArtifacts(opt.work, rep)
			fmt.Fprintf(os.Stderr, "batch %d/%d 失败: HTTP %d\n%s\n", b.Index, len(batches), status, bodySnippet(body))
			if hint := authHint(status, body); hint != "" {
				fmt.Fprintln(os.Stderr, hint)
			}
			return fmt.Errorf("batch %d/%d 导入失败: %w", b.Index, len(batches), err)
		}
		var res batchImportData
		if err := json.Unmarshal(data, &res); err != nil {
			rep.Error = fmt.Sprintf("batch %d/%d: 解析 data 失败: %v", b.Index, len(batches), err)
			_ = writeImportArtifacts(opt.work, rep)
			return fmt.Errorf("batch %d/%d 响应解析失败: %w", b.Index, len(batches), err)
		}
		rep.Batches[i].Inserted = res.Inserted
		rep.Batches[i].Updated = res.Updated
		rep.Batches[i].HTTP = status
		rep.Batches[i].ElapsedMS = elapsed.Milliseconds()
		fmt.Printf("batch %d/%d  items=%d  inserted=%d updated=%d  elapsed=%.1fs\n",
			b.Index, len(batches), len(b.Items), res.Inserted, res.Updated, elapsed.Seconds())
	}
	fmt.Printf("导入完成: %d 批 / %d 条，耗时 %.1fs\n", len(batches), len(items), time.Since(started).Seconds())

	// 3. 发布快照。
	pubStart := time.Now()
	pubBody, err := json.Marshal(struct {
		Note string `json:"note"`
	}{Note: note})
	if err != nil {
		return fmt.Errorf("序列化发布请求失败: %w", err)
	}
	status, body, err := cli.do(http.MethodPost, pathPublish, pubBody)
	if err != nil {
		rep.Error = fmt.Sprintf("publish: %v", err)
		_ = writeImportArtifacts(opt.work, rep)
		return fmt.Errorf("发布快照请求失败: %w", err)
	}
	data, err := decodeEnvelope(status, body)
	if err != nil {
		rep.Error = fmt.Sprintf("publish: %v", err)
		_ = writeImportArtifacts(opt.work, rep)
		fmt.Fprintf(os.Stderr, "publish 失败: HTTP %d\n%s\n", status, bodySnippet(body))
		if hint := authHint(status, body); hint != "" {
			fmt.Fprintln(os.Stderr, hint)
		}
		return fmt.Errorf("发布快照失败: %w", err)
	}
	var pub publishData
	if err := json.Unmarshal(data, &pub); err != nil {
		rep.Error = fmt.Sprintf("publish: 解析 data 失败: %v", err)
		_ = writeImportArtifacts(opt.work, rep)
		return fmt.Errorf("发布快照响应解析失败: %w", err)
	}
	rep.Publish = &publishReport{
		Note:      note,
		Version:   pub.Version,
		RuleCount: pub.RuleCount,
		Checksum:  pub.Checksum,
		Status:    pub.Status,
		HTTP:      status,
		ElapsedMS: time.Since(pubStart).Milliseconds(),
	}
	fmt.Printf("publish: HTTP %d  version=%d  rule_count=%d  checksum=%s  status=%s\n",
		status, pub.Version, pub.RuleCount, pub.Checksum, pub.Status)

	// 4. 导入后运行时状态 + 断言。
	// 发布快照只做 Notify，引擎在后台异步重建快照，所以这里必须轮询到新版本
	// 生效为止，否则断言会读到发布前的旧状态。
	after, err := waitForRuntime(cli, pub.Version)
	if err != nil {
		rep.Error = fmt.Sprintf("runtime after: %v", err)
		_ = writeImportArtifacts(opt.work, rep)
		return fmt.Errorf("读取导入后运行时状态失败: %w", err)
	}
	rep.RuntimeAfter = after
	printRuntime("runtime after ", after)

	rep.Assertions = assertRuntime(before, after)
	failed := 0
	for _, a := range rep.Assertions {
		verdict := "PASS"
		if !a.Pass {
			verdict = "FAIL"
			failed++
		}
		fmt.Printf("assert %-26s %s  (%s)\n", a.Name, verdict, a.Detail)
	}

	if err := writeImportArtifacts(opt.work, rep); err != nil {
		return err
	}
	if failed > 0 {
		fmt.Printf("断言失败 %d 项，详见 %s\n", failed, filepath.Join(opt.work, "import.md"))
	}
	return nil
}

// resolveImportAuth 决定鉴权方式：JWT 优先，x-api-key 兜底。
//
// GateX 的 /api/v1/gatex/admin/* 面由 httpapi AdminScope 把关，硬性要求
// auth_method == "jwt"，x-api-key 会被 403 GATEX_JWT_REQUIRED 拒绝，
// 所以 api-key 只保留为兜底并在 stderr 警告。
func resolveImportAuth(opt *options) (jwt, apiKey string, err error) {
	if v := strings.TrimSpace(opt.jwt); v != "" {
		return v, "", nil
	}
	if v := strings.TrimSpace(os.Getenv("GATEX_ADMIN_JWT")); v != "" {
		return v, "", nil
	}
	if v := strings.TrimSpace(opt.apiKey); v != "" {
		warnAPIKeyFallback()
		return "", v, nil
	}
	if v := strings.TrimSpace(os.Getenv("GATEX_ADMIN_API_KEY")); v != "" {
		warnAPIKeyFallback()
		return "", v, nil
	}
	return "", "", fmt.Errorf("缺少鉴权凭据：GateX admin 面要求平台管理员 JWT，用 -jwt 或环境变量 GATEX_ADMIN_JWT 提供" +
		"（x-api-key 仅作兜底，用 -api-key 或 GATEX_ADMIN_API_KEY）")
}

func warnAPIKeyFallback() {
	fmt.Fprintln(os.Stderr, "警告: 未提供 JWT，回退到 x-api-key；GateX /api/v1/gatex/admin/* 通常只认平台管理员 JWT"+
		"（403 GATEX_JWT_REQUIRED），建议改用 -jwt 或 GATEX_ADMIN_JWT")
}

// authHeader 返回 dry-run 里展示的鉴权头（未提供时给占位符）。
func authHeader(opt *options) string {
	for _, v := range []string{opt.jwt, os.Getenv("GATEX_ADMIN_JWT")} {
		if v = strings.TrimSpace(v); v != "" {
			return "Authorization: Bearer " + v
		}
	}
	for _, v := range []string{opt.apiKey, os.Getenv("GATEX_ADMIN_API_KEY")} {
		if v = strings.TrimSpace(v); v != "" {
			return "x-api-key: " + v
		}
	}
	return "Authorization: Bearer <GATEX_ADMIN_JWT>"
}

// publishNote 生成快照备注，sha 取自词库仓库 HEAD（短 sha）。
func publishNote(src string) string {
	sha := lexiconSHA(src)
	if sha == "" {
		sha = "unknown"
	}
	return fmt.Sprintf("import Sensitive-lexicon %s (shadow)", sha)
}

func lexiconSHA(src string) string {
	if src == "" {
		src = defaultSrcDir
	}
	out, err := exec.Command("git", "-C", src, "rev-parse", "HEAD").Output()
	if err != nil {
		return ""
	}
	sha := strings.TrimSpace(string(out))
	if len(sha) > 8 {
		sha = sha[:8]
	}
	return sha
}

func fetchRuntime(cli *importClient) (*runtimeStatus, error) {
	status, body, err := cli.do(http.MethodGet, pathRuntime, nil)
	if err != nil {
		return nil, err
	}
	data, err := decodeEnvelope(status, body)
	if err != nil {
		return nil, err
	}
	var st runtimeStatus
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("解析运行时状态失败: %w", err)
	}
	return &st, nil
}

// waitForRuntime 轮询运行时状态，直到引擎加载到 wantVersion 或超时。
//
// 发布快照是异步热更新：publish 返回时引擎可能还没重建完快照，直接读一次
// 会拿到旧版本，让 snapshot_version_advanced 断言假红。
func waitForRuntime(cli *importClient, wantVersion int64) (*runtimeStatus, error) {
	deadline := time.Now().Add(importReloadTimeout)
	for {
		st, err := fetchRuntime(cli)
		if err != nil {
			return nil, err
		}
		if st.SnapshotVersion >= wantVersion || time.Now().After(deadline) {
			return st, nil
		}
		time.Sleep(importReloadPoll)
	}
}

func printRuntime(label string, st *runtimeStatus) {
	fmt.Printf("%s: ready=%t enabled=%t snapshot_version=%d loaded_rules=%d keyword_count=%d whitelist_count=%d ac_nodes=%d last_build_ms=%d last_error=%q\n",
		label, st.Ready, st.Enabled, st.SnapshotVersion, st.LoadedRules, st.KeywordCount,
		st.WhitelistCount, st.ACNodes, st.LastBuildMS, st.LastError)
}

// assertRuntime 校验发布后的引擎状态。FAIL 只记录，不中断。
func assertRuntime(before, after *runtimeStatus) []assertion {
	return []assertion{
		{Name: "ready", Pass: after.Ready, Detail: fmt.Sprintf("ready=%t", after.Ready)},
		{Name: "snapshot_version_advanced", Pass: after.SnapshotVersion > before.SnapshotVersion,
			Detail: fmt.Sprintf("before=%d after=%d", before.SnapshotVersion, after.SnapshotVersion)},
		{Name: "loaded_rules_positive", Pass: after.LoadedRules > 0,
			Detail: fmt.Sprintf("loaded_rules=%d", after.LoadedRules)},
		{Name: "ac_nodes_positive", Pass: after.ACNodes > 0,
			Detail: fmt.Sprintf("ac_nodes=%d", after.ACNodes)},
		{Name: "last_build_ms_sane", Pass: after.LastBuildMS >= 0 && after.LastBuildMS <= importMaxSaneBuildMS,
			Detail: fmt.Sprintf("last_build_ms=%d (0..%d)", after.LastBuildMS, importMaxSaneBuildMS)},
	}
}

// ---------------------------------------------------------------------------
// dry-run
// ---------------------------------------------------------------------------

func printImportPlan(rep *importReport, batches []importBatch, note, auth string) {
	fmt.Printf("import 计划（dry-run，不发请求）\n")
	fmt.Printf("  源文件:   %s\n", rep.Source)
	fmt.Printf("  目标:     %s\n", rep.BaseURL)
	fmt.Printf("  规则总数: %d\n", rep.TotalRules)
	fmt.Printf("  每批条数: %d\n", rep.BatchSize)
	fmt.Printf("  批次数:   %d\n", rep.BatchCount)
	fmt.Printf("  总字节:   %d (%.2f MiB)\n", rep.TotalBytes, float64(rep.TotalBytes)/(1<<20))
	for _, b := range batches {
		fmt.Printf("  batch %d: items=%d bytes=%d\n", b.Index, len(b.Items), len(b.Body))
	}

	bodyFile := filepath.Join(filepath.Dir(rep.Source), "import-batch-1.json")
	if len(batches) > 0 {
		if err := os.WriteFile(bodyFile, batches[0].Body, 0o644); err != nil {
			fmt.Printf("\n（首批请求体写入 %s 失败: %v）\n", bodyFile, err)
			bodyFile = "<首批请求体文件>"
		}
	}

	fmt.Printf("\n首批 curl 等价命令:\n")
	fmt.Printf("curl -sS -X POST '%s%s' \\\n  -H 'Content-Type: application/json' \\\n  -H '%s' \\\n  --data-binary @%s\n",
		rep.BaseURL, pathBatchImport, auth, bodyFile)

	fmt.Printf("\n发布 curl 等价命令:\n")
	fmt.Printf("curl -sS -X POST '%s%s' \\\n  -H 'Content-Type: application/json' \\\n  -H '%s' \\\n  -d '{\"note\":\"%s\"}'\n",
		rep.BaseURL, pathPublish, auth, note)
}

// ---------------------------------------------------------------------------
// 产物落盘
// ---------------------------------------------------------------------------

func writeImportArtifacts(work string, rep *importReport) error {
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化 import.json 失败: %w", err)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(filepath.Join(work, "import.json"), raw, 0o644); err != nil {
		return fmt.Errorf("写 import.json 失败: %w", err)
	}
	if err := os.WriteFile(filepath.Join(work, "import.md"), []byte(renderImportMarkdown(rep)), 0o644); err != nil {
		return fmt.Errorf("写 import.md 失败: %w", err)
	}
	return nil
}

func renderImportMarkdown(rep *importReport) string {
	var b strings.Builder
	mode := "真实导入"
	if rep.DryRun {
		mode = "dry-run（未发请求）"
	}
	fmt.Fprintf(&b, "# lexicon-tool import\n\n")
	fmt.Fprintf(&b, "| 项 | 值 |\n|---|---|\n")
	fmt.Fprintf(&b, "| 时间 | %s |\n", rep.GeneratedAt)
	fmt.Fprintf(&b, "| 模式 | %s |\n", mode)
	fmt.Fprintf(&b, "| 目标 | %s |\n", rep.BaseURL)
	fmt.Fprintf(&b, "| 源文件 | %s |\n", rep.Source)
	fmt.Fprintf(&b, "| 规则总数 | %d |\n", rep.TotalRules)
	fmt.Fprintf(&b, "| 每批条数 | %d |\n", rep.BatchSize)
	fmt.Fprintf(&b, "| 批次数 | %d |\n", rep.BatchCount)
	fmt.Fprintf(&b, "| 总字节 | %d (%.2f MiB) |\n", rep.TotalBytes, float64(rep.TotalBytes)/(1<<20))
	if rep.Error != "" {
		fmt.Fprintf(&b, "| 错误 | %s |\n", rep.Error)
	}

	fmt.Fprintf(&b, "\n## 批次\n\n| # | items | bytes | inserted | updated | HTTP | elapsed |\n|---|---|---|---|---|---|---|\n")
	for _, br := range rep.Batches {
		fmt.Fprintf(&b, "| %d | %d | %d | %d | %d | %d | %dms |\n",
			br.Index, br.Items, br.Bytes, br.Inserted, br.Updated, br.HTTP, br.ElapsedMS)
	}

	if p := rep.Publish; p != nil {
		fmt.Fprintf(&b, "\n## 快照发布\n\n| version | rule_count | checksum | status | HTTP | note |\n|---|---|---|---|---|---|\n")
		fmt.Fprintf(&b, "| %d | %d | %s | %s | %d | %s |\n",
			p.Version, p.RuleCount, p.Checksum, p.Status, p.HTTP, p.Note)
	}

	if rep.RuntimeBefore != nil || rep.RuntimeAfter != nil {
		fmt.Fprintf(&b, "\n## 运行时\n\n| 字段 | before | after |\n|---|---|---|\n")
		for _, row := range runtimeRows(rep.RuntimeBefore, rep.RuntimeAfter) {
			fmt.Fprintf(&b, "| %s | %s | %s |\n", row[0], row[1], row[2])
		}
	}

	if len(rep.Assertions) > 0 {
		fmt.Fprintf(&b, "\n## 断言\n\n| 断言 | 结果 | 说明 |\n|---|---|---|\n")
		for _, a := range rep.Assertions {
			verdict := "PASS"
			if !a.Pass {
				verdict = "FAIL"
			}
			fmt.Fprintf(&b, "| %s | %s | %s |\n", a.Name, verdict, a.Detail)
		}
	}
	return b.String()
}

func runtimeRows(before, after *runtimeStatus) [][3]string {
	cell := func(st *runtimeStatus, f func(*runtimeStatus) string) string {
		if st == nil {
			return "-"
		}
		return f(st)
	}
	b := func(v bool) string {
		if v {
			return "true"
		}
		return "false"
	}
	return [][3]string{
		{"ready", cell(before, func(s *runtimeStatus) string { return b(s.Ready) }), cell(after, func(s *runtimeStatus) string { return b(s.Ready) })},
		{"enabled", cell(before, func(s *runtimeStatus) string { return b(s.Enabled) }), cell(after, func(s *runtimeStatus) string { return b(s.Enabled) })},
		{"snapshot_version", cell(before, func(s *runtimeStatus) string { return fmt.Sprint(s.SnapshotVersion) }), cell(after, func(s *runtimeStatus) string { return fmt.Sprint(s.SnapshotVersion) })},
		{"loaded_rules", cell(before, func(s *runtimeStatus) string { return fmt.Sprint(s.LoadedRules) }), cell(after, func(s *runtimeStatus) string { return fmt.Sprint(s.LoadedRules) })},
		{"keyword_count", cell(before, func(s *runtimeStatus) string { return fmt.Sprint(s.KeywordCount) }), cell(after, func(s *runtimeStatus) string { return fmt.Sprint(s.KeywordCount) })},
		{"whitelist_count", cell(before, func(s *runtimeStatus) string { return fmt.Sprint(s.WhitelistCount) }), cell(after, func(s *runtimeStatus) string { return fmt.Sprint(s.WhitelistCount) })},
		{"ac_nodes", cell(before, func(s *runtimeStatus) string { return fmt.Sprint(s.ACNodes) }), cell(after, func(s *runtimeStatus) string { return fmt.Sprint(s.ACNodes) })},
		{"last_build_ms", cell(before, func(s *runtimeStatus) string { return fmt.Sprint(s.LastBuildMS) }), cell(after, func(s *runtimeStatus) string { return fmt.Sprint(s.LastBuildMS) })},
		{"last_error", cell(before, func(s *runtimeStatus) string { return s.LastError }), cell(after, func(s *runtimeStatus) string { return s.LastError })},
	}
}
