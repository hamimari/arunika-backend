"""nature-clip: the self-hosted recognition service behind Tanya Alam.

It classifies a photo against the label set the backend pushes, and returns
keys and scores only. It never names anything itself, stores no photo and
writes nothing to disk: the words a child hears come from the reviewed library
in the backend.

It is reachable on the internal network only; the Go adapter (nature/bioclip.go)
is its only client.
"""
from __future__ import annotations

import logging
import threading
import time
from typing import List, Optional

import numpy as np
from contextlib import asynccontextmanager

from fastapi import FastAPI, File, Form, HTTPException, Request, UploadFile
from fastapi.responses import JSONResponse
from pydantic import BaseModel, Field

from . import config
from .images import BadImage, preprocess
from .labels import LabelStore
from .model import Model, softmax

logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
log = logging.getLogger("nature-clip")

model = Model()
labels = LabelStore(model, keep=config.LABEL_SETS_CACHED)
# One photo at a time, so this service can never starve Postgres or the API.
gate = threading.BoundedSemaphore(config.MAX_CONCURRENCY)


@asynccontextmanager
async def lifespan(_: FastAPI):
    """Loads the model once, before the first photo."""
    model.load()
    yield


# No docs and no OpenAPI: this service is internal and has one client.
app = FastAPI(title="nature-clip", docs_url=None, redoc_url=None, openapi_url=None, lifespan=lifespan)


class Label(BaseModel):
    key: str
    prompt: str = ""
    scientific_name: str = ""
    gbif_key: int = 0
    group: str = ""


class LabelSet(BaseModel):
    version: str = Field(min_length=1)
    labels: List[Label]


@app.get("/health")
def health() -> dict:
    """Liveness and what is loaded, for compose and the deploy check."""
    return {
        "ok": model.ready,
        "model": model.name,
        "revision": model.meta.get("revision", ""),
        "label_sets": labels.versions,
        "concurrency": config.MAX_CONCURRENCY,
    }


@app.post("/labels")
def put_labels(body: LabelSet) -> dict:
    """Embeds a label set. Called by the backend when the live library changes."""
    if not body.labels:
        raise HTTPException(status_code=422, detail="a label set needs at least one label")
    if len(body.labels) > 20000:
        raise HTTPException(status_code=422, detail="label set is too large")
    started = time.monotonic()
    enc = labels.put(body.version, [l.model_dump() for l in body.labels])
    return {
        "labels_version": enc.version,
        "labels": len(enc.keys),
        "took_ms": int((time.monotonic() - started) * 1000),
    }


@app.post("/classify")
async def classify(
    image: UploadFile = File(...),
    labels_version: str = Form(...),
    group: str = Form(""),
    top_k: int = Form(5),
) -> JSONResponse:
    """Classifies one photo against an embedded label set.

    409 means the set is not embedded here: the caller pushes it to /labels and
    tries again. That is the only way a label set arrives, so this service can
    never answer with words of its own.
    """
    enc = labels.get(labels_version)
    if enc is None:
        return JSONResponse(status_code=409, content={"need_labels": True, "labels_version": ""})

    data = await image.read()
    if not data:
        raise HTTPException(status_code=422, detail="empty image")
    if len(data) > config.MAX_IMAGE_BYTES:
        raise HTTPException(status_code=413, detail="image is too large")
    try:
        pixels = preprocess(data, model.image_size)
    except BadImage as exc:
        raise HTTPException(status_code=422, detail=f"bad image: {exc}") from exc

    top_k = max(1, min(int(top_k or 5), 20))
    started = time.monotonic()
    if not gate.acquire(timeout=3.0):
        # Better a fast refusal than a queue: the caller falls back inside its
        # own time budget and the child still gets an answer.
        raise HTTPException(status_code=503, detail="busy")
    try:
        with model.lock:
            vector = model.encode_image(pixels)
    finally:
        gate.release()

    scores = softmax(model.logit_scale * (enc.matrix @ vector))
    order = np.argsort(-scores)[:top_k]
    return JSONResponse(
        content={
            "labels_version": enc.version,
            "model": model.name,
            "took_ms": int((time.monotonic() - started) * 1000),
            "results": [{"key": enc.keys[int(i)], "score": round(float(scores[int(i)]), 6)} for i in order],
        }
    )


@app.exception_handler(Exception)
async def _unhandled(_: Request, exc: Exception) -> JSONResponse:
    # Nothing about the photo or the labels goes into the response.
    log.exception("classify failed: %s", exc)
    return JSONResponse(status_code=500, content={"error": "internal error"})
