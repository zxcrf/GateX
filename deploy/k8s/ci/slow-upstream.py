#!/usr/bin/env python3
"""Slow streaming upstream for the graceful-shutdown e2e (kind-e2e.sh step 7).

An OpenAI-compatible Chat Completions endpoint that streams one chunk per
SLOW_INTERVAL seconds (default 1), max_tokens chunks in all, then the usage
chunk and data: [DONE]. Non-stream requests get one JSON answer.

  python3 slow-upstream.py [port]        # default 8000

Standard library only, so it runs in a plain python image.
"""
import json
import os
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

INTERVAL = float(os.environ.get("SLOW_INTERVAL", "1"))


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.0"  # body ends when the connection closes

    def log_message(self, fmt, *args):
        sys.stderr.write("slow-upstream: " + (fmt % args) + "\n")

    def do_GET(self):
        body = b'{"object":"list","data":[{"id":"e2e-slow","object":"model"}]}'
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        n = int(self.headers.get("Content-Length") or 0)
        req = json.loads(self.rfile.read(n) or b"{}")
        model = req.get("model") or "e2e-slow"
        chunks = max(1, int(req.get("max_tokens") or req.get("max_completion_tokens") or 1))
        usage = {"prompt_tokens": 12, "completion_tokens": chunks, "total_tokens": 12 + chunks}
        if not req.get("stream"):
            body = json.dumps({
                "id": "chatcmpl-e2e", "object": "chat.completion", "created": int(time.time()), "model": model,
                "choices": [{"index": 0, "message": {"role": "assistant", "content": "ok"}, "finish_reason": "stop"}],
                "usage": usage,
            }).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Cache-Control", "no-cache")
        self.end_headers()

        def chunk(delta, finish=None, extra=None):
            obj = {"id": "chatcmpl-e2e", "object": "chat.completion.chunk", "created": int(time.time()),
                   "model": model, "choices": [{"index": 0, "delta": delta, "finish_reason": finish}]}
            if extra:
                obj.update(extra)
            self.wfile.write(b"data: " + json.dumps(obj).encode() + b"\n\n")
            self.wfile.flush()

        try:
            chunk({"role": "assistant", "content": ""})
            for i in range(1, chunks + 1):
                time.sleep(INTERVAL)
                chunk({"content": "tok%d " % i})
            chunk({}, "stop")
            self.wfile.write(b"data: " + json.dumps({
                "id": "chatcmpl-e2e", "object": "chat.completion.chunk", "created": int(time.time()),
                "model": model, "choices": [], "usage": usage}).encode() + b"\n\n")
            self.wfile.write(b"data: [DONE]\n\n")
            self.wfile.flush()
        except (BrokenPipeError, ConnectionResetError):
            pass


if __name__ == "__main__":
    port = int(sys.argv[1]) if len(sys.argv) > 1 else 8000
    ThreadingHTTPServer.daemon_threads = True
    ThreadingHTTPServer(("0.0.0.0", port), Handler).serve_forever()
