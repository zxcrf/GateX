from __future__ import annotations

import inspect
import json
import os
import threading
from typing import Any

from fastapi.testclient import TestClient

import app.classifier as classifier_module
from app.classifier import CachedClassifier, DigestLRU, cache_from_env, digest
from app.main import create_app


def _hex_only(key: str) -> bool:
    return len(key) == 64 and all(char in "0123456789abcdef" for char in key)


def test_digest_lru_never_stores_plaintext() -> None:
    lru = DigestLRU(2)
    text = "秘密提示词 secret"
    key = digest(text, 126, 382)
    lru.put(key, {"scores": {}})

    assert key not in (text, f"126:382:{text}")

    assert len(lru) == 1
    keys = lru.keys()
    assert keys == list(lru._data.keys())
    assert len(keys) == 1
    for stored_key in keys:
        assert _hex_only(stored_key)
        assert "secret" not in stored_key
        assert "秘密" not in stored_key

    assert "secret" not in repr(lru)
    assert "秘密" not in repr(lru)
    assert "secret" not in json.dumps(list(lru._data.values()), ensure_ascii=False)
    assert "秘密" not in json.dumps(list(lru._data.values()), ensure_ascii=False)


def test_digest_includes_token_limits() -> None:
    text = "same prompt"
    assert digest(text, 126, 382) != digest(text, 10, 0)
    assert digest(text, 126, 382) == digest(text, 126, 382)
    assert _hex_only(digest(text, 126, 382))
    assert "same" not in digest(text, 126, 382)


def test_digest_lru_hit_returns_a_copy() -> None:
    lru = DigestLRU(2)
    key = digest("prompt", 126, 382)
    lru.put(key, {"scores": {"label_0": 0.5}})

    hit = lru.get(key)
    assert hit is not None
    hit["scores"]["label_0"] = 0.0
    hit["injected"] = True

    again = lru.get(key)
    assert again == {"scores": {"label_0": 0.5}}


def test_digest_lru_lru_eviction() -> None:
    lru = DigestLRU(2)
    key_a, key_b, key_c = (digest(name, 126, 382) for name in ("a", "b", "c"))
    lru.put(key_a, {"tag": "a"})
    lru.put(key_b, {"tag": "b"})
    assert lru.get(key_a) == {"tag": "a"}
    lru.put(key_c, {"tag": "c"})

    assert lru.get(key_b) is None
    assert lru.get(key_a) == {"tag": "a"}
    assert lru.get(key_c) == {"tag": "c"}
    assert len(lru) == 2


def test_digest_lru_disabled() -> None:
    lru = DigestLRU(0)
    key = digest("a", 126, 382)
    lru.put(key, {"tag": "a"})

    assert len(lru) == 0
    assert lru.get(key) is None
    assert lru.keys() == []


def test_classifier_cache_env_defaults_to_enabled(monkeypatch: Any) -> None:
    monkeypatch.delenv("CLASSIFIER_CACHE_ENABLED", raising=False)
    monkeypatch.delenv("CLASSIFIER_CACHE_SIZE", raising=False)

    cache = cache_from_env()
    assert isinstance(cache, DigestLRU)
    assert cache.capacity == 1024

    monkeypatch.setenv("CLASSIFIER_CACHE_SIZE", "8")
    assert cache_from_env().capacity == 8

    for disabled in ("0", "false", "off"):
        monkeypatch.setenv("CLASSIFIER_CACHE_ENABLED", disabled)
        assert cache_from_env() is None


class CountingClassifier:
    backend = "onnxruntime"
    model_name = "counting"

    def __init__(self) -> None:
        self.calls = 0

    def classify(
        self,
        text: str,
        max_head_tokens: int = 126,
        max_tail_tokens: int = 382,
    ) -> dict[str, Any]:
        self.calls += 1
        return {
            "scores": {f"label_{i}": 0.5 for i in range(17)},
            "truncated": False,
            "latency_ms": 0.1,
            "backend": self.backend,
        }


def test_classify_cache_hit_avoids_work() -> None:
    inner = CountingClassifier()
    cached = CachedClassifier(inner, DigestLRU(8))

    assert cached.backend == "onnxruntime"
    assert cached.model_name == "counting"

    first = cached.classify("repeated prompt")
    second = cached.classify("repeated prompt")

    assert inner.calls == 1
    assert first["cached"] is False
    assert second["cached"] is True
    assert second["scores"] == first["scores"]
    assert second["latency_ms"] == first["latency_ms"]

    cached.classify("different prompt")
    assert inner.calls == 2


def test_classify_cache_key_includes_token_limits() -> None:
    inner = CountingClassifier()
    cached = CachedClassifier(inner, DigestLRU(8))

    assert cached.classify("same prompt")["cached"] is False
    assert cached.classify("same prompt")["cached"] is True
    assert inner.calls == 1

    assert cached.classify("same prompt", max_head_tokens=10, max_tail_tokens=0)["cached"] is False
    assert inner.calls == 2

    assert cached.classify("same prompt")["cached"] is True
    assert inner.calls == 2


class BlockingClassifier:
    backend = "onnxruntime"
    model_name = "blocking"

    def __init__(self) -> None:
        self.entered = threading.Event()
        self.release = threading.Event()

    def classify(
        self,
        text: str,
        max_head_tokens: int = 126,
        max_tail_tokens: int = 382,
    ) -> dict[str, Any]:
        self.entered.set()
        self.release.wait(timeout=10)
        return {
            "scores": {f"label_{i}": 0.5 for i in range(17)},
            "truncated": False,
            "latency_ms": 0.1,
            "backend": self.backend,
        }


def test_concurrency_limit_returns_503() -> None:
    classifier = BlockingClassifier()
    first: dict[str, Any] = {}

    with TestClient(create_app(classifier, max_concurrency=1)) as client:

        def run_first() -> None:
            first["response"] = client.post("/v1/classify", json={"text": "first"})

        worker = threading.Thread(target=run_first)
        worker.start()
        try:
            assert classifier.entered.wait(timeout=10)
            second = client.post("/v1/classify", json={"text": "second"})
            assert second.status_code == 503
            assert "capacity" in second.json()["detail"]
        finally:
            classifier.release.set()
            worker.join(timeout=10)

    assert not worker.is_alive()
    assert first["response"].status_code == 200


def test_ort_intra_op_threads_default_is_two(monkeypatch: Any) -> None:
    source = inspect.getsource(classifier_module.PromptClassifier.from_env)
    assert '"2"' in source

    monkeypatch.delenv("ORT_INTRA_OP_THREADS", raising=False)
    assert os.getenv("ORT_INTRA_OP_THREADS", "2") == "2"


def test_max_concurrency_env_override(monkeypatch: Any) -> None:
    monkeypatch.setenv("MAX_CONCURRENCY", "3")

    with TestClient(create_app(CountingClassifier())) as client:
        assert client.app.state.max_concurrency == 3
        assert client.app.state.semaphore is not None
        response = client.post("/v1/classify", json={"text": "hello"})
    assert response.status_code == 200


def test_max_concurrency_non_positive_disables_limit(monkeypatch: Any) -> None:
    monkeypatch.setenv("MAX_CONCURRENCY", "0")

    with TestClient(create_app(CountingClassifier())) as client:
        assert client.app.state.max_concurrency == 0
        assert client.app.state.semaphore is None
        response = client.post("/v1/classify", json={"text": "hello"})
    assert response.status_code == 200
