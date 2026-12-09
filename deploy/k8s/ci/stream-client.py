#!/usr/bin/env python3
"""Clients for the graceful-shutdown e2e (kind-e2e.sh step 7).

  stream-client.py stream <base url> <api key> <chunks> [model]
      One streaming Chat Completions request through GateX, read the way an SDK
      reads it. Succeeds only when every chunk, the finish chunk and
      data: [DONE] arrive and the response ends without a read error.

  stream-client.py short <base url> <api key> <seconds> [workers] [model]
      Short streaming requests (one chunk each), from <workers> threads, each on
      a new connection, for <seconds>. Succeeds only when every request does.

Prints one JSON line with the result; exit status 0 on success.
Standard library only.
"""
import http.client
import json
import sys
import threading
import time
import urllib.parse

DEFAULT_MODEL = "deepseek-v4-flash"


def one_stream(base, key, chunks, model, timeout=60):
    """Returns (ok, detail)."""
    u = urllib.parse.urlsplit(base)
    conn = http.client.HTTPConnection(u.hostname, u.port or 80, timeout=timeout)
    body = json.dumps({"model": model, "stream": True, "max_tokens": chunks,
                       "messages": [{"role": "user", "content": "graceful shutdown e2e"}]})
    started = time.time()
    got, finished, done, errors = 0, False, False, []
    try:
        conn.request("POST", u.path.rstrip("/") + "/v1/chat/completions", body=body,
                     headers={"Authorization": "Bearer " + key, "Content-Type": "application/json"})
        resp = conn.getresponse()
        if resp.status != 200:
            return False, {"status": resp.status, "body": resp.read(500).decode("utf-8", "replace")}
        while True:
            line = resp.readline()  # raises on a cut connection (IncompleteRead, reset)
            if not line:
                break
            line = line.decode("utf-8", "replace").strip()
            if not line.startswith("data:"):
                if line.startswith("event: error"):
                    errors.append(line)
                continue
            data = line[5:].strip()
            if data == "[DONE]":
                done = True
                continue
            obj = json.loads(data)
            if "error" in obj:
                errors.append(obj["error"])
                continue
            for ch in obj.get("choices") or []:
                if (ch.get("delta") or {}).get("content", "").startswith("tok"):
                    got += 1
                if ch.get("finish_reason"):
                    finished = True
    except Exception as e:  # a read error: exactly what must not happen
        return False, {"read_error": repr(e), "chunks": got, "elapsed": round(time.time() - started, 1)}
    finally:
        conn.close()
    ok = got == chunks and finished and done and not errors
    return ok, {"chunks": got, "finish": finished, "done": done, "errors": errors,
                "elapsed": round(time.time() - started, 1)}


def main():
    if len(sys.argv) < 5 or sys.argv[1] not in ("stream", "short"):
        sys.exit(__doc__)
    mode, base, key = sys.argv[1], sys.argv[2], sys.argv[3]
    if mode == "stream":
        chunks = int(sys.argv[4])
        model = sys.argv[5] if len(sys.argv) > 5 else DEFAULT_MODEL
        ok, detail = one_stream(base, key, chunks, model, timeout=max(60, chunks))
        print(json.dumps({"mode": "stream", "ok": ok, "want_chunks": chunks, **detail}), flush=True)
        sys.exit(0 if ok else 1)

    seconds = float(sys.argv[4])
    workers = int(sys.argv[5]) if len(sys.argv) > 5 else 4
    model = sys.argv[6] if len(sys.argv) > 6 else DEFAULT_MODEL
    deadline = time.time() + seconds
    lock = threading.Lock()
    stats = {"ok": 0, "failed": 0, "failures": []}

    def worker():
        while time.time() < deadline:
            ok, detail = one_stream(base, key, 1, model, timeout=60)
            with lock:
                if ok:
                    stats["ok"] += 1
                else:
                    stats["failed"] += 1
                    if len(stats["failures"]) < 10:
                        stats["failures"].append(detail)
            time.sleep(0.2)

    threads = [threading.Thread(target=worker) for _ in range(workers)]
    for t in threads:
        t.start()
    for t in threads:
        t.join()
    ok = stats["failed"] == 0 and stats["ok"] > 0
    print(json.dumps({"mode": "short", "ok": ok, "seconds": seconds, "workers": workers, **stats}), flush=True)
    sys.exit(0 if ok else 1)


if __name__ == "__main__":
    main()
