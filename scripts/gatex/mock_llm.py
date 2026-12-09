#!/usr/bin/env python3
"""GateX 测试用 Mock LLM 桩（OpenAI /v1 兼容，纯标准库）。

行为控制（请求头，对 GateX 侧完全透明）：
  X-Mock-TTFT-Ms           首包（内容/思考）延迟，默认 120
  X-Mock-Jitter-Ms         延迟抖动（均匀 ±），默认 0
  X-Mock-Duration-Ms       总生成时长预算（按 60 tok/s 摊分），默认 1000
  X-Mock-Status            强制返回指定 HTTP 错误状态（如 429/500/400）
  X-Mock-Fail-After-Chunks 流式输出 N 个 chunk 后断流（不发 [DONE]）
  X-Mock-Tokens            强制返回 token 数（默认按输出长度估算）
"""
import json
import random
import re
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlparse

# 全局行为覆盖（POST /ctrl 设置，测试脚本经宿主端口 18090 控制）
OVERRIDE = {"ttft_ms": None, "duration_ms": None, "status": None, "fail_after_chunks": None}
OV_LOCK = threading.Lock()

MODELS = [
    {"id": "mock-flash", "object": "model", "created": 1700000000, "owned_by": "gatex-mock"},
    {"id": "mock-pro", "object": "model", "created": 1700000000, "owned_by": "gatex-mock"},
    {"id": "mock-slow", "object": "model", "created": 1700000000, "owned_by": "gatex-mock"},
]

CHUNKS = [
    "Mock ", "LLM ", "upstream ", "works. ", "This ", "is ", "a ", "deterministic ",
    "test ", "response ", "for ", "GateX ", "QoS ", "and ", "routing. ", "OK.",
]


def hdr(handler, name, default):
    v = handler.headers.get(name)
    if v is None:
        return default
    try:
        return int(v)
    except ValueError:
        return default


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    server_version = "MockLLM/1.0"

    def log_message(self, fmt, *args):  # keep output quiet
        return

    def _send(self, code, body, ctype="application/json"):
        data = json.dumps(body).encode()
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def _read_body(self):
        ln = int(self.headers.get("Content-Length") or 0)
        if ln <= 0:
            return {}
        raw = self.rfile.read(ln)
        try:
            return json.loads(raw.decode("utf-8"))
        except Exception:
            return {}

    def do_GET(self):
        path = urlparse(self.path).path
        if path == "/v1/models":
            self._send(200, {"object": "list", "data": MODELS})
        elif path == "/ctrl":
            with OV_LOCK:
                self._send(200, {"ok": True, "override": dict(OVERRIDE)})
        else:
            self._send(404, {"error": {"message": "not found", "type": "invalid_request_error", "code": "not_found"}})

    def do_POST(self):
        path = urlparse(self.path).path
        if path == "/ctrl":
            ctrl = self._read_body()
            with OV_LOCK:
                if ctrl.get("reset"):
                    OVERRIDE.update({"ttft_ms": None, "duration_ms": None, "status": None, "fail_after_chunks": None})
                for k in ("ttft_ms", "duration_ms", "status", "fail_after_chunks"):
                    if k in ctrl:
                        OVERRIDE[k] = int(ctrl[k]) if k != "status" else (int(ctrl[k]) if ctrl[k] else None)
                snap = dict(OVERRIDE)
            self._send(200, {"ok": True, "override": snap})
            return
        if path != "/v1/chat/completions":
            self._send(404, {"error": {"message": "not found", "type": "invalid_request_error", "code": "not_found"}})
            return
        body = self._read_body()
        model = body.get("model") or "mock-flash"
        stream = bool(body.get("stream"))

        with OV_LOCK:
            ov = dict(OVERRIDE)
        forced = ov.get("status") or hdr(self, "X-Mock-Status", 0)
        if forced:
            self._send(forced, {"error": {"message": f"mock forced status {forced}", "type": "server_error", "code": "mock_status"}})
            return

        default_ttft = 5000 if model == "mock-slow" else 120
        ttft = ov.get("ttft_ms") or hdr(self, "X-Mock-TTFT-Ms", default_ttft)
        jitter = hdr(self, "X-Mock-Jitter-Ms", 0)
        duration = ov.get("duration_ms") or hdr(self, "X-Mock-Duration-Ms", 1000)
        fail_after = ov.get("fail_after_chunks") or hdr(self, "X-Mock-Fail-After-Chunks", 0)
        forced_tokens = hdr(self, "X-Mock-Tokens", 0)

        # 模拟首字延迟（含随机抖动）
        time.sleep(max(0.0, (ttft + random.uniform(-jitter, jitter)) / 1000.0))

        prompt_tokens = max(1, len((body.get("messages") or [{}])[0].get("content", "")) // 4)
        output = "".join(CHUNKS)
        out_tokens = forced_tokens or max(8, len(output) // 4)
        usage = {
            "prompt_tokens": prompt_tokens,
            "completion_tokens": out_tokens,
            "total_tokens": prompt_tokens + out_tokens,
            "prompt_tokens_details": {"cached_tokens": 0},
            "completion_tokens_details": {"reasoning_tokens": 0},
        }

        if not stream:
            time.sleep(max(0.0, (duration - ttft) / 1000.0))
            self._send(200, {
                "id": "chatcmpl-mock",
                "object": "chat.completion",
                "model": model,
                "choices": [{"index": 0, "message": {"role": "assistant", "content": output}, "finish_reason": "stop"}],
                "usage": usage,
            })
            return

        # ---- SSE 流式 ----
        self.close_connection = True
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Cache-Control", "no-cache")
        self.send_header("Connection", "close")
        self.end_headers()

        def sse(obj):
            try:
                self.wfile.write(("data: " + json.dumps(obj) + "\n\n").encode())
                self.wfile.flush()
            except Exception:
                return False
            return True

        role_chunk = {"id": "chatcmpl-mock", "object": "chat.completion.chunk", "model": model,
                      "choices": [{"index": 0, "delta": {"role": "assistant"}, "finish_reason": None}]}
        if not sse(role_chunk):
            return

        total = len(output)
        emitted = 0
        sent = 0
        while emitted < total:
            piece = output[emitted: emitted + 8]
            emitted += len(piece)
            if not sse({"id": "chatcmpl-mock", "object": "chat.completion.chunk", "model": model,
                        "choices": [{"index": 0, "delta": {"content": piece}, "finish_reason": None}]}):
                return
            sent += 1
            if fail_after and sent >= fail_after:
                # 按注入断流：保留已发 chunk，不发 finish_reason 与 [DONE]，由 close_connection=True 立即关闭连接触发 EOF
                self.close_connection = True
                try:
                    self.wfile.flush()
                except Exception:
                    pass
                return
            # 按 duration 摊分生成速度
            time.sleep(max(0.0, (duration / max(16, total // 8)) / 1000.0))

        if not sse({"id": "chatcmpl-mock", "object": "chat.completion.chunk", "model": model,
                    "choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}]}):
            return
        sse({"id": "chatcmpl-mock", "object": "chat.completion.chunk", "model": model,
             "choices": [], "usage": usage})
        sse({})  # [DONE] 由客户端按空 data 判定
        try:
            self.wfile.write(("data: [DONE]\n\n").encode())
            self.wfile.flush()
        except Exception:
            pass


def main():
    port = int(sys.argv[sys.argv.index("--port") + 1]) if "--port" in sys.argv else 8090
    host = sys.argv[sys.argv.index("--host") + 1] if "--host" in sys.argv else "0.0.0.0"
    srv = ThreadingHTTPServer((host, port), Handler)
    print(f"mock-llm listening on {host}:{port}", flush=True)
    try:
        srv.serve_forever()
    except KeyboardInterrupt:
        pass


if __name__ == "__main__":
    main()
