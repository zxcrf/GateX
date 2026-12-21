from __future__ import annotations

from typing import Any

from fastapi.testclient import TestClient

from app.main import create_app


class FakeClassifier:
    backend = "onnxruntime"
    model_name = "fake-model"

    def classify(
        self,
        text: str,
        max_head_tokens: int = 126,
        max_tail_tokens: int = 382,
    ) -> dict[str, Any]:
        return {
            "scores": {f"label_{i}": 0.5 for i in range(17)},
            "truncated": len(text) > 10,
            "latency_ms": 0.1,
            "backend": self.backend,
        }


def test_healthz() -> None:
    with TestClient(create_app(FakeClassifier())) as client:
        response = client.get("/healthz")
    assert response.status_code == 200
    assert response.json() == {
        "status": "ok",
        "backend": "onnxruntime",
        "model": "fake-model",
    }


def test_classify_returns_seventeen_scores_and_metadata() -> None:
    with TestClient(create_app(FakeClassifier())) as client:
        response = client.post("/v1/classify", json={"text": "hello"})
    assert response.status_code == 200
    body = response.json()
    assert set(body) == {"scores", "truncated", "latency_ms", "backend"}
    assert len(body["scores"]) == 17
    assert all(key.startswith("label_") for key in body["scores"])
    assert body["truncated"] is False
    assert body["backend"] == "onnxruntime"
    assert "latency_ms" in body


def test_classify_rejects_invalid_token_limits() -> None:
    with TestClient(create_app(FakeClassifier())) as client:
        response = client.post(
            "/v1/classify",
            json={"text": "hello", "max_head_tokens": 300, "max_tail_tokens": 300},
        )
    assert response.status_code == 422


def test_classify_does_not_invent_cached_flag() -> None:
    with TestClient(create_app(FakeClassifier())) as client:
        response = client.post("/v1/classify", json={"text": "hello"})
    assert response.status_code == 200
    body = response.json()
    assert set(body) == {"scores", "truncated", "latency_ms", "backend"}
    assert "cached" not in body


def test_classify_passes_through_cached_flag() -> None:
    class CachedFakeClassifier(FakeClassifier):
        def classify(
            self,
            text: str,
            max_head_tokens: int = 126,
            max_tail_tokens: int = 382,
        ) -> dict[str, Any]:
            return {**super().classify(text, max_head_tokens, max_tail_tokens), "cached": True}

    with TestClient(create_app(CachedFakeClassifier())) as client:
        response = client.post("/v1/classify", json={"text": "hello"})
    assert response.status_code == 200
    body = response.json()
    assert set(body) == {"scores", "truncated", "latency_ms", "backend", "cached"}
    assert body["cached"] is True
