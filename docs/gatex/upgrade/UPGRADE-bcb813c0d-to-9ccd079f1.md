# GateX 升级文档：bcb813c0d → 9ccd079f1

适用于已部署 GateX、镜像来自 `harbor.cloud.com/token-next` 的集群（命名空间 `gatex`）。
发布包：GitHub Release `gatex-9ccd079f1` 里的 `gatex-k8s-9ccd079f1-amd64.tar.gz`。

这次现场要用**小模型透传**（私有协议小模型固定入口），所以比单纯升级多两步：

1. 上传镜像（第 1 节）
2. 在 `upgrade.env` 里多写一行 `GATEX_FIXED_PASSTHROUGH_ENABLED=true`，然后执行 `./upgrade.sh`（第 2 节）
3. 在管理页面接入 16 个小模型并发布（第 3 节）
4. 调通以后，把调用方的地址从旧网关换成 GateX（第 4 节）

仍然不需要改 yaml。

| 文件 | 用途 |
|---|---|
| `upgrade.sh` | 升级和改配置的脚本 |
| `upgrade.env.example` | 配置模板，复制成 `upgrade.env` 后修改 |
| `images/`、`SHA256SUMS` | 给上传镜像的人用 |
| `README.md`、`RELEASE-NOTES.md` | 发布包的通用说明。ES 日志的开法见 `README.md` 第 3 节，和上一版写法相同 |
| `deploy.sh`、`gatex-k8s.yaml`、`CAPACITY.md` | 全新安装用，升级用不到（上一版的 `gatex-k8s-harbor.yaml` 改成了这几个文件） |

## 1. 上传镜像（由负责镜像的人执行）

```sh
shasum -a 256 -c SHA256SUMS
docker load -i images/gatex-9ccd079f1-linux-amd64.tar.gz
docker tag gatex:9ccd079f1 harbor.cloud.com/token-next/gatex:9ccd079f1
docker push harbor.cloud.com/token-next/gatex:9ccd079f1
```

## 2. 升级，同时打开小模型固定入口

在能执行 `kubectl` 的机器上：

```sh
cp upgrade.env.example upgrade.env
echo 'GATEX_FIXED_PASSTHROUGH_ENABLED=true' >> upgrade.env
DRY_RUN=1 ./upgrade.sh      # 先看会改什么，不动集群
./upgrade.sh
```

`DRY_RUN` 列出的变化应该只有这两项：

```
== Changes
  image                                        harbor.cloud.com/token-next/gatex:bcb813c0d -> harbor.cloud.com/token-next/gatex:9ccd079f1
  GATEX_FIXED_PASSTHROUGH_ENABLED              (not set) -> true
  request log after this run                   off
```

已经开了请求体日志的现场，最后一行显示 `on -> <ES 地址>`。如果多出别的项，先查 `upgrade.env`，确认没问题再执行。

脚本的流程和上一版一样：先和集群对比，问 `[y/N]`；换镜像前用 `pg_dump` 备份数据库到 `backups/`；只写 `upgrade.env` 里出现的键；一次替换一个 Pod；最后检查。这一版有两处不同：

- **没有新增数据库迁移。** 检查阶段显示 `migrations applied by this upgrade: none`，这是正常的。
- **脚本不会检查小模型开关有没有生效**，升级完成后要手动确认一次：

  ```sh
  kubectl -n gatex logs -l app=gatex --prefix --tail=-1 | grep fixed_passthrough
  ```

  每个 Pod 应该有一行 `gatex.fixed_passthrough: enabled`，`routes` 是 16。什么都没输出，就说明开关没有生效。

**升级后管理页面换了地址**：从 `http://<节点IP>:30080/` 改到 `http://<节点IP>:30080/gatex/`，旧地址和书签会自动跳转过去。大模型 API（`/v1/...`）的地址不变，客户端不用改。要换成别的路径或者回到根路径，在 `upgrade.env` 里写 `GATEX_CONTEXT_PATH=/ai-gateway`（或 `/`），再执行一次 `./upgrade.sh`。

## 3. 接入小模型（管理员在管理页面操作）

### 3.1 先确认 GateX 的 Pod 能连上小模型

16 个小模型的 IP 和端口在客户的《小模型汇总》表里，由研发单独提供，不写在这份文档里。把表里所有不重复的 `IP:端口` 填进 `HOSTS`，然后执行：

```sh
HOSTS="<IP:端口> <IP:端口> ..."
for a in $HOSTS; do
  printf '%-22s ' "$a"
  kubectl -n gatex exec deploy/gatex -c gatex -- sh -c "wget -S -q -T 5 -O /dev/null http://$a/ 2>&1 | grep -m1 HTTP/ || echo 不通"
done
```

显示 `HTTP/1.1 ...` 就说明能连上，404、405 也算。显示 `不通` 的，要请网络或防火墙放通 Pod 到这个地址的访问。现场的实际地址和表里不一样时，以现场为准。

### 3.2 每个模型做两步

1. **模型供应商 → 接入私有化部署**
   - 协议：**私有协议透传**
   - Base URL：填完整的服务地址，带路径，也就是 `http://<IP:端口>` 加上下表的「调用路径」。例如 whisper-asr 填 `http://<whisper-asr 的 IP:端口>/gc_tele/asr`
   - 对外编码、上游模型 ID：都填下表的「模型编码」
   - API Key：只有「上游 Key」一栏写着「需要」的（qwen3 两个）才填，Key 由研发单独提供
   - 并发：表单默认是 8，也就是同一时刻最多 8 个请求发往这个上游，多出来的要排队，等不到就会被拒绝。按上游的承载能力和旧网关上的高峰流量调大，最大 10000
   - 这类账号保存时不做连接测试（测试要发聊天请求，私有协议的上游答不了），这是正常的
2. **模型目录 → 这个编码**：来源选刚建的账号，计费方式选「按次」，单价填 0，然后发布。发布后等几秒再调用，刚发布时可能返回 503。
   - 可用范围选「所有人」：所有调用方都能用
   - 可用范围选「仅授权成员」：只限制带 GateX Key 的调用，不带 Key 的调用不受影响

| 调用路径 | 模型编码 | 类型 | 上游 Key |
|---|---|---|---|
| /v1/asr | funasr-audio | 语音识别 | — |
| /tuling/asr/v21/ist/async/process | asr-async-process | 语音识别 | — |
| /tuling/asrc/v3/process | asr-process | 语音识别 | — |
| /gc_tele/asr | whisper-asr | 语音识别 | — |
| /gc_telegpt/imageOCR | pic-imageocr | 图像识别 | — |
| /gc_telegpt/sn_mac | sn-mac | 图像识别 | — |
| /gc_telecv/fiberDetailDet | pic-fiberdetaildet | 图像识别 | — |
| /gc_telecv/port_status_detect | pic-portstatusdetect | 图像识别 | — |
| /gc_telecv/opticalBoxDet | pic-opticalboxdet | 图像识别 | — |
| /gc_telecv/fttrImgQuality | pic-fttrimgquality | 图像识别 | — |
| /gc_telecv/fiberFullDet | pic-fiberfulldet | 图像识别 | — |
| /gc_telecv/fiberBoxDet | pic-fiberboxdet | 图像识别 | — |
| /apiaccess/textembedding/embeddings | pangu-s-text-embedding | 向量 | — |
| /image_feature | pg-image-feature | 向量 | — |
| /qwen3/v1/embeddings | qwen3-embedding-0.6b | 向量 | 需要 |
| /qwen3/v1/rerank | qwen3-reranker-0.6b | 重排 | 需要 |

16 条调用路径已经内置在这个版本里，现场不用配置路径。向量和重排请求体里的 `model`（比如 `qwen3-embedding-0.6B`）会原样发给上游，不用和编码一致。

### 3.3 表里还要和客户确认的

- **sn-mac**：直连样例的请求体字段是 `imageBase64`，走网关的样例是 `image`。透传不改字段，以上游实际接受的为准。
- **asr-async-process**：上游按请求里的 `callback` 地址直接回调调用方，回调不经过 GateX，也不会被记录。
- **两个 tuling 语音模型**：样例里带了 `Cookie: JSESSIONID=…`，GateX 会把调用方的 Cookie 原样带给上游。如果这个 Cookie 应该由平台统一持有，要另外开发。
- **pic-imageocr**：表里只有旧网关的样例，没有直连地址，暂按表中「服务地址」一栏配置。

## 4. 调通，然后切换调用方

调用方的请求**一个字都不用改**，只是把地址从旧网关换成 GateX：

```
旧：POST http://<旧网关地址>/gc_tele/asr
新：POST http://<节点IP>:30080/gc_tele/asr
```

原来带的请求头（Higress 的旧 Key、上游自己的 Key、Host、Cookie）都可以照样带着。

切换之前，先用一条请求试一下：

```sh
curl -sS -i -X POST http://<节点IP>:30080/qwen3/v1/embeddings \
  -H 'Content-Type: application/json' \
  -d '{"model":"qwen3-embedding-0.6B","input":"测试"}'
```

收到上游返回的结果就算调通。到「调用明细」里能看到这条记录，Key 是「小模型固定入口」，费用是 0。

**调用记在谁名下：**
- 带了有效的 GateX Key：记在这个 Key 名下，并照常校验 Key 的状态、过期时间、IP 规则和成员的模型授权。
- 没带 Key，或者带的不是 GateX Key（比如 Higress 的旧 Key、上游自己的 Key）：直接放行，记在系统账号「小模型固定入口」名下，同时记下客户端 IP。这个系统账号是第一次有这类调用时自动建的，现场什么都不用建。

**常见返回码：**

| 返回 | 原因 |
|---|---|
| 上游自己的状态码和内容 | 原样转回，包括上游报的错 |
| 404 | 开关没开；或者这个编码还没发布；或者带了 GateX Key，但这个成员没有该模型的授权 |
| 503 | 还没有发布任何模型；或者刚发布几秒，调度还没刷新 |
| 401 / 403 | 带的 GateX Key 已禁用、已过期，或者不满足 IP 规则 |
| 502 | 连不上上游，回到 3.1 查网络 |

**前面有反向代理或 Ingress 按路径转发时**，除了 `/gatex/`（管理页面）和 `/v1/`（大模型 API，`/v1/asr` 也在这下面），还要转发小模型的这几个路径前缀：`/gc_tele/`、`/gc_telegpt/`、`/gc_telecv/`、`/tuling/`、`/apiaccess/`、`/qwen3/`、`/image_feature`。直接访问 NodePort 30080 的不用管。

## 5. 小模型透传是怎么工作的（现场答疑用）

- **不计费**：每次调用写一条用量记录，费用恒为 0，模型目录里填了价格也不会生效；也不看余额。
- **原样转发**：请求方法、query、请求体（逐字节）和请求头原样发到服务地址。只去掉调用方的凭据（`Authorization`、`x-api-key` 等）和 `Host` 等少数头。账号里填了 Key 的，用 `Authorization: Bearer <账号 Key>` 发给上游。上游返回的状态码、`Content-Type` 和响应体原样转回。只有连不上上游时才换账号重试。
- **请求体日志（ES）只记元数据**，不保存请求体和响应体（里面通常是 base64 编码的图片或音频）。请求体大小上限默认 256 MB。
- **不支持**流式输出和 WebSocket（等上游响应完整读完再返回），也不支持异步回调回流。
- 透传账号**不会**被 `/v1/chat/completions`、`/v1/embeddings` 等标准入口选中。
- **关闭**：把 `upgrade.env` 里的值改成 `GATEX_FIXED_PASSTHROUGH_ENABLED=false`，执行 `./upgrade.sh`，这 16 条路径之后都返回 404。

## 6. 回退

```sh
kubectl -n gatex rollout undo deployment/gatex
```

这个版本没有数据库迁移，旧版本可以直接运行。回退之后：

- 16 条小模型路径会返回 404，所以**要先把调用方切回旧网关**再回退。
- 管理页面回到根路径。
- 后台已经建好的透传账号和模型都保留，旧版本不会选中它们；以后重新升级就能直接用。
- ConfigMap 里的 `GATEX_FIXED_PASSTHROUGH_ENABLED` 旧版本不认，留着没有影响。

只有数据本身出了问题时才用备份恢复，这样会丢掉备份之后的数据：

```sh
kubectl -n gatex scale deployment/gatex --replicas=0
kubectl -n gatex exec -i gatex-postgres-0 -c postgres -- \
  sh -c 'pg_restore -U "$POSTGRES_USER" -d "$POSTGRES_DB" --clean --if-exists' < backups/<备份文件>.dump
kubectl -n gatex set image deployment/gatex gatex=harbor.cloud.com/token-next/gatex:bcb813c0d
kubectl -n gatex scale deployment/gatex --replicas=3
```

## 7. 本次数据库迁移

无。

## 8. 本次新增功能

- **小模型固定入口**：客户的 16 个私有协议小模型（语音识别、图像识别/OCR、向量、重排）按原路径接入，调用方只换地址。开关是 `GATEX_FIXED_PASSTHROUGH_ENABLED`，默认关闭。
- 模型供应商「私有化部署」新增「私有协议透传」协议。
- 管理页面默认放在 `/gatex/` 下，可以用 `GATEX_CONTEXT_PATH` 改；`/v1` 等 API 的地址不变。
- 新增标准的 `/v1/rerank` 接口（Jina / Cohere / vLLM 格式），分组、选号、计费和限流都和 `/v1/embeddings` 一样。
- 公共分组的 `/v1/embeddings`、`/v1/rerank` 请求体里缺 `model` 时返回 400，以前误报成 404。
- AIStack 迁移：新增管理接口，可以按指定的 Key 原值给成员建 Key；还有配套的导入工具，在源码里，不在镜像里，现场升级用不到。
- 发布包改由 GitHub 自动构建和测试，新增全新安装脚本 `deploy.sh`。
