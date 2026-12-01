# backend/internal/pkg/websearch/

## Responsibility

Web 搜索的 **Provider Abstraction + Load Balancing Layer**。为网关的「服务端 web_search 工具」提供统一搜索能力，屏蔽 Brave / Tavily / Exa 三家 API 差异，并按配额做加权负载均衡与故障转移。

## Design

**Strategy 模式**（`provider.go`）：唯一接口

```go
type Provider interface {
    Name() string
    Search(ctx context.Context, req SearchRequest) (*SearchResponse, error)
}
```

三个实现 `BraveProvider` / `TavilyProvider` / `ExaProvider`，各自 `NewXxxProvider(apiKey, httpClient)` 构造，内部把厂商响应映射为统一 `SearchResult{URL, Title, Snippet, PageAge}`。`ProviderTypeBrave/Tavily/Exa` 为字符串标识。

**Manager 作为 Facade + Scheduler**（`manager.go`）：`Manager{configs, redis, clientCache}` 持有全部 `ProviderConfig`，对外只暴露 `SearchWithBestProvider(ctx, req) (*SearchResponse, providerType, error)`。

**配额加权选择算法**（`selectByQuotaWeight`）：

1. `filterAvailableProviders`：剔除无 APIKey、已过期（`ExpiresAt`）、代理被标记不可用的候选。
2. `computeWeights`：从 Redis 读已用量，`weight = 剩余配额`（`QuotaLimit == 0` 视为无限）。
3. `partitionByQuota`：分成「有配额」与「无配额」两组。
4. `sortByStableRandomWeight`：组内按权重做**稳定随机排序**（避免同权重时总是打同一家）。
5. `mergeWeightedResults`：有配额组优先，按 `capacity` 截断。

**配额记账（Redis + Lua 原子脚本）**：`quotaIncrScript` 原子地「检查上限 + 自增」，`tryReserveQuota` 返回 `(allowed, incremented)`；搜索失败时 `rollbackQuota` 回滚。key 前缀 `websearch:quota:`，TTL 由 `SubscribedAt` 起算月度重置（`quotaTTLBuffer = 24h`，无订阅日期时 `defaultQuotaTTL = 31d + buffer`）。

**代理不可用熔断**：`proxyUnavailableKey = "websearch:proxy_unavailable:%d"`，TTL `5min`。`isProxyError(err)` 命中后 `markProxyUnavailable`。关键区分：**账号级代理**故障直接返回 `ErrProxyUnavailable`（让上层切账号，因为所有 provider 共用同一代理）；**provider 级代理**故障则 `continue` 试下一家。

**HTTP client 缓存**：`clientCache map[string]*http.Client` + `clientMu`，按代理 URL 复用，`maxCachedClients = 100` 上限。超时常量：`proxyDialTimeout = 3s`、`proxyTLSTimeout = 3s`、`searchDataTimeout = 60s`、`searchRequestTimeout = 63s`。

**响应体防护**：各 provider 用 `io.LimitReader(resp.Body, maxResponseSize)` 限读，错误信息经 `truncateBody`（`helpers.go`）截断，避免日志爆炸。

## Flow

```
调用方 SearchWithBestProvider(ctx, SearchRequest{Query, MaxResults, ProxyURL})
  → 空 query 校验
  → filterAvailableProviders（key / 过期 / 代理熔断）
  → selectByQuotaWeight（Redis 读用量 → 加权稳定随机排序）
  → for each 候选:
       tryReserveQuota（Lua 原子检查+自增）
       executeSearch（按 Type 构造 Provider，注入代理 client）
       成功 → return (resp, providerType, nil)
       失败 → rollbackQuota；代理错误 → markProxyUnavailable（账号级则直接 ErrProxyUnavailable）
  → 全部失败 → error
```

`MaxResults <= 0` 时回落 `defaultMaxResults = 5`，各 provider 再按自身上限夹取（如 `braveMaxCount`）。

## Integration

- **被消费**：`internal/handler/gateway_web_search.go`（HTTP 入口）、`internal/server/http.go`（Manager 装配）；`internal/service/websearch_config.go`（从 settings 构造 `[]ProviderConfig`）、`gateway_websearch_emulation.go`（把搜索能力模拟成上游工具调用）。
- **依赖**：`github.com/redis/go-redis/v9`（配额与熔断状态）、`internal/pkg/proxyutil`（代理 client 构造）、标准库 `net/http`/`crypto/tls`/`math/rand`。
- **关键 API**：`NewManager`、`SearchWithBestProvider`、`NewBraveProvider`/`NewTavilyProvider`/`NewExaProvider`、`Provider` 接口、`ErrProxyUnavailable`。
- **错误契约**：`ErrProxyUnavailable` 需被上层识别为「切换账号」信号，而非普通搜索失败。
