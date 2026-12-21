# GateX Auto-Router Decision Service

Single-container CPU inference service for the GateX auto model router.
It loads a local ONNX prompt-complexity model and exposes the locked
`/healthz` and `/v1/classify` contract.

## Runtime

```bash
MODEL_HOST_DIR=/path/to/multilingual-prompt-task-complexity-small \
  docker compose -f deploy/docker-compose.auto-router.yml up -d --build
```

The model directory must contain `config.json`, `tokenizer.json` and
`onnx/model_quantized.onnx` (or the file selected by `ONNX_FILE`).

## Environment

| Variable | Default | Purpose |
|---|---|---|
| `MODEL_DIR` | `/models/model` | Local model directory |
| `MODEL_NAME` | directory name | Name returned by `/healthz` |
| `ONNX_FILE` | `onnx/model_quantized.onnx` | ONNX file relative to `MODEL_DIR` |
| `ORT_INTRA_OP_THREADS` | `2` | CPU intra-op threads (`<=0` keeps ORT default) |
| `CLASSIFIER_CACHE_ENABLED` | `1` | Digest-keyed LRU cache (`0`/`false`/`off` disables) |
| `CLASSIFIER_CACHE_SIZE` | `1024` | Cache capacity in prompts |
| `MAX_CONCURRENCY` | `8` | In-flight `/v1/classify` requests before `503` (`<=0` unlimited) |

The cache is keyed by `sha256("<max_head_tokens>:<max_tail_tokens>:<text>")`, so
the token limits are part of the key; the plaintext prompt is never stored as a
key nor written to logs.

## API

`GET /healthz`

```json
{"status":"ok","backend":"onnxruntime","model":"..."}
```

`POST /v1/classify`

```json
{"text":"...","max_head_tokens":126,"max_tail_tokens":382}
```

The response contains all 17 independent sigmoid scores under `scores`
(snake_case keys), plus `truncated`, `latency_ms`, `backend` and `cached`
(`true` when served from the digest LRU). When the concurrency limit is
exhausted the endpoint answers `503` with `{"detail":"classifier at capacity"}`.

## Tests

```bash
cd decision-service
python -m pytest -q
```

The quantization comparison test runs when `MODEL_DIR` points at a mounted
model directory; otherwise it is skipped.
