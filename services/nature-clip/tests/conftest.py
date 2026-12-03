"""Test setup: a stub model, so the tests need no exported ONNX file.

The stub embeds text and images as small deterministic vectors, which is enough
to check the service's own behaviour: what it refuses, what it caches and what
it answers.
"""
from __future__ import annotations

import hashlib
import threading

import numpy as np
import pytest

from app import main as service


class StubModel:
    name = "stub"
    image_size = 32
    logit_scale = 10.0

    def __init__(self) -> None:
        self._lock = threading.Lock()
        self.image_calls = 0
        self.prompt_calls = 0

    def load(self) -> None:
        pass

    @property
    def ready(self) -> bool:
        return True

    @property
    def meta(self) -> dict:
        return {"revision": "stub-rev"}

    @property
    def lock(self):
        return self._lock

    def _vector(self, text: str) -> np.ndarray:
        digest = hashlib.sha256(text.encode()).digest()[:8]
        v = np.frombuffer(digest, dtype=np.uint8).astype(np.float32)
        return v / np.linalg.norm(v)

    def encode_prompts(self, prompts, batch: int = 32) -> np.ndarray:
        self.prompt_calls += 1
        return np.stack([self._vector(p) for p in prompts])

    def encode_image(self, pixels) -> np.ndarray:
        self.image_calls += 1
        # The stub answers by the mean pixel, so a test can aim at a label by
        # painting an image; the first label always wins here.
        return self._vector("image")


@pytest.fixture()
def client(monkeypatch):
    from fastapi.testclient import TestClient

    from app.labels import LabelStore

    stub = StubModel()
    monkeypatch.setattr(service, "model", stub)
    monkeypatch.setattr(service, "labels", LabelStore(stub, keep=2))
    monkeypatch.setattr(service, "gate", threading.BoundedSemaphore(1))
    with TestClient(service.app) as c:
        c.stub = stub
        yield c


@pytest.fixture()
def jpeg() -> bytes:
    import io

    from PIL import Image

    buf = io.BytesIO()
    Image.new("RGB", (64, 64), (40, 120, 60)).save(buf, format="JPEG")
    return buf.getvalue()
