from __future__ import annotations

import os
from pathlib import Path

import pytest

from app.classifier import PromptClassifier, load_labels, sigmoid, slice_token_ids, snake_case


def test_snake_case() -> None:
    assert snake_case("taskCodeGeneration") == "task_code_generation"
    assert snake_case("contextual_knowledge") == "contextual_knowledge"


def test_sigmoid_is_independent_and_bounded() -> None:
    assert sigmoid(0.0) == pytest.approx(0.5)
    assert sigmoid(100.0) == pytest.approx(1.0)
    assert sigmoid(-100.0) == pytest.approx(0.0)


def test_slice_token_ids_short_text_is_unchanged() -> None:
    ids = list(range(10))
    kept, truncated = slice_token_ids(ids, 126, 382)
    assert kept == ids
    assert truncated is False


def test_slice_token_ids_keeps_head_and_tail() -> None:
    ids = list(range(1000))
    kept, truncated = slice_token_ids(ids, 126, 382)
    assert kept == ids[:126] + ids[-382:]
    assert len(kept) == 508
    assert truncated is True


def test_slice_token_ids_supports_zero_limits() -> None:
    ids = list(range(1000))
    assert slice_token_ids(ids, 10, 0) == (ids[:10], True)
    assert slice_token_ids(ids, 0, 10) == (ids[-10:], True)


def test_load_labels_requires_seventeen_entries() -> None:
    with pytest.raises(ValueError):
        load_labels({"id2label": {"0": "only_one"}})


def _model_dir() -> Path:
    return Path(os.getenv("MODEL_DIR", "/models/model"))


@pytest.mark.skipif(not (_model_dir() / "config.json").is_file(), reason="model not mounted")
def test_quantized_onnx_matches_fp32_onnx() -> None:
    model_dir = _model_dir()
    quantized = PromptClassifier(model_dir, onnx_file="onnx/model_quantized.onnx")
    fp32 = PromptClassifier(model_dir, onnx_file="onnx/model.onnx")

    samples = [
        "请帮我写一封给客户的邮件，说明本周五的系统维护会延迟到晚上十点。",
        "请审查以下代码变更：\n"
        + ("diff --git a/router.go b/router.go\n+func selectTier() { /* ... */ }\n" * 80),
        "一个仓库有 12 个货架，每个货架 5 层，每层放 8 箱。请分步骤计算剩余箱数。",
    ]

    max_diff = 0.0
    for text in samples:
        q = quantized.classify(text)
        f = fp32.classify(text)
        for label in quantized.labels:
            max_diff = max(max_diff, abs(q["scores"][label] - f["scores"][label]))

    print(f"quantized vs fp32 max_abs_diff={max_diff:.8f}")
    assert max_diff < 0.01
