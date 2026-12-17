from __future__ import annotations

import json
import math
import os
import re
import time
from pathlib import Path
from typing import Any

import numpy as np
import onnxruntime as ort
from tokenizers import Tokenizer


def snake_case(name: str) -> str:
    value = re.sub(r"(?<!^)(?=[A-Z])", "_", name).lower()
    value = re.sub(r"[^a-z0-9_]+", "_", value).strip("_")
    return value


def sigmoid(value: float) -> float:
    if value >= 0:
        z = math.exp(-value)
        return 1.0 / (1.0 + z)
    z = math.exp(value)
    return z / (1.0 + z)


def slice_token_ids(
    ids: list[int], max_head_tokens: int, max_tail_tokens: int
) -> tuple[list[int], bool]:
    if max_head_tokens < 0 or max_tail_tokens < 0:
        raise ValueError("token limits must be non-negative")
    if max_head_tokens + max_tail_tokens == 0:
        raise ValueError("at least one token limit must be positive")

    limit = max_head_tokens + max_tail_tokens
    if len(ids) <= limit:
        return list(ids), False

    if max_tail_tokens == 0:
        kept = ids[:max_head_tokens]
    elif max_head_tokens == 0:
        kept = ids[-max_tail_tokens:]
    else:
        kept = ids[:max_head_tokens] + ids[-max_tail_tokens:]
    return list(kept), True


def load_labels(config: dict[str, Any]) -> list[str]:
    id2label = config.get("id2label")
    if not isinstance(id2label, dict) or len(id2label) != 17:
        raise ValueError("model config must define exactly 17 id2label entries")

    items = sorted(((int(key), value) for key, value in id2label.items()), key=lambda item: item[0])
    labels = [snake_case(str(value)) for _, value in items]
    if len(set(labels)) != len(labels):
        raise ValueError("model labels must be unique after snake_case normalization")
    return labels


class PromptClassifier:
    backend = "onnxruntime"

    def __init__(
        self,
        model_dir: str | Path,
        onnx_file: str = "onnx/model_quantized.onnx",
        intra_op_threads: int = 0,
        model_name: str | None = None,
    ) -> None:
        self.model_dir = Path(model_dir)
        config_path = self.model_dir / "config.json"
        tokenizer_path = self.model_dir / "tokenizer.json"
        onnx_path = self.model_dir / onnx_file

        for path in (config_path, tokenizer_path, onnx_path):
            if not path.is_file():
                raise FileNotFoundError(f"required model file not found: {path}")

        config = json.loads(config_path.read_text(encoding="utf-8"))
        self.labels = load_labels(config)
        self.tokenizer = Tokenizer.from_file(str(tokenizer_path))
        self.tokenizer.no_truncation()

        options = ort.SessionOptions()
        options.inter_op_num_threads = 1
        options.graph_optimization_level = ort.GraphOptimizationLevel.ORT_ENABLE_ALL
        if intra_op_threads > 0:
            options.intra_op_num_threads = intra_op_threads

        self.session = ort.InferenceSession(
            str(onnx_path),
            sess_options=options,
            providers=["CPUExecutionProvider"],
        )
        self.input_names = {item.name for item in self.session.get_inputs()}
        self.model_name = (
            model_name
            or os.getenv("MODEL_NAME")
            or config.get("_name_or_path")
            or self.model_dir.name
        )

    @classmethod
    def from_env(cls) -> "PromptClassifier":
        model_dir = os.getenv("MODEL_DIR", "/models/model")
        onnx_file = os.getenv("ONNX_FILE", "onnx/model_quantized.onnx")
        threads = int(os.getenv("ORT_INTRA_OP_THREADS", "0"))
        return cls(model_dir=model_dir, onnx_file=onnx_file, intra_op_threads=threads)

    def classify(
        self,
        text: str,
        max_head_tokens: int = 126,
        max_tail_tokens: int = 382,
    ) -> dict[str, Any]:
        started = time.perf_counter()
        ids = self.tokenizer.encode(text).ids
        kept, truncated = slice_token_ids(ids, max_head_tokens, max_tail_tokens)

        feeds: dict[str, np.ndarray] = {
            "input_ids": np.asarray([kept], dtype=np.int64),
            "attention_mask": np.ones((1, len(kept)), dtype=np.int64),
        }
        if "token_type_ids" in self.input_names:
            feeds["token_type_ids"] = np.zeros((1, len(kept)), dtype=np.int64)

        logits = self.session.run(None, feeds)[0][0]
        return {
            "scores": {
                label: float(sigmoid(float(logit)))
                for label, logit in zip(self.labels, logits)
            },
            "truncated": truncated,
            "latency_ms": round((time.perf_counter() - started) * 1000.0, 3),
            "backend": self.backend,
        }
