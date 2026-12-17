from __future__ import annotations

from contextlib import asynccontextmanager
from typing import Any

from fastapi import FastAPI, HTTPException, Request
from pydantic import BaseModel, Field, model_validator

from .classifier import PromptClassifier


class ClassifyRequest(BaseModel):
    text: str = Field(..., max_length=1_000_000)
    max_head_tokens: int = Field(default=126, ge=0, le=512)
    max_tail_tokens: int = Field(default=382, ge=0, le=512)

    @model_validator(mode="after")
    def validate_token_limits(self) -> "ClassifyRequest":
        if self.max_head_tokens + self.max_tail_tokens == 0:
            raise ValueError("at least one token limit must be positive")
        if self.max_head_tokens + self.max_tail_tokens > 512:
            raise ValueError("max_head_tokens + max_tail_tokens must not exceed 512")
        return self


def create_app(classifier: PromptClassifier | None = None) -> FastAPI:
    @asynccontextmanager
    async def lifespan(app: FastAPI):
        app.state.classifier = classifier or PromptClassifier.from_env()
        yield

    app = FastAPI(title="GateX Auto-Router Decision Service", lifespan=lifespan)

    def get_classifier(request: Request) -> PromptClassifier:
        instance = getattr(request.app.state, "classifier", None)
        if instance is None:
            raise HTTPException(status_code=503, detail="classifier is not ready")
        return instance

    @app.get("/healthz")
    def healthz(request: Request) -> dict[str, str]:
        instance = get_classifier(request)
        return {
            "status": "ok",
            "backend": instance.backend,
            "model": instance.model_name,
        }

    @app.post("/v1/classify")
    def classify(payload: ClassifyRequest, request: Request) -> dict[str, Any]:
        instance = get_classifier(request)
        return instance.classify(
            text=payload.text,
            max_head_tokens=payload.max_head_tokens,
            max_tail_tokens=payload.max_tail_tokens,
        )

    return app


app = create_app()
