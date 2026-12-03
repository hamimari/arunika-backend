"""The CLIP-style model behind nature-clip.

BioCLIP answers a prompt: the image is encoded once, every label's prompt is
encoded once per label set and cached, and the answer is the softmax over their
similarities. So a photo costs one image encode, which is what has to fit in
the time budget on a 2 vCPU VPS; the text side is paid once when a species goes
live.
"""
from __future__ import annotations

import json
import logging
import os
import threading
from dataclasses import dataclass
from typing import List

import numpy as np

from . import config

log = logging.getLogger(__name__)


@dataclass
class Encoded:
    """Unit-length embeddings of a label set, in the order it was given."""

    version: str
    keys: List[str]
    matrix: np.ndarray  # (labels, dim), float32, rows unit-length


class Model:
    """Loads the exported ONNX model and encodes images and prompts.

    The image session and the text session are separate exports, so a photo
    never loads the text weights and the other way round.
    """

    def __init__(self, model_dir: str | None = None, name: str | None = None) -> None:
        self.dir = model_dir or config.MODEL_DIR
        self.name = name or config.MODEL_NAME
        self._lock = threading.Lock()
        self._image = None
        self._text = None
        self._tokenizer = None
        self._meta = {}

    # ── loading ────────────────────────────────────────────────────────────
    def load(self) -> None:
        """Loads the sessions. Called once at startup, never per request."""
        import onnxruntime as ort  # imported here so tests can stub the model

        opts = ort.SessionOptions()
        opts.intra_op_num_threads = config.THREADS
        opts.inter_op_num_threads = 1
        opts.graph_optimization_level = ort.GraphOptimizationLevel.ORT_ENABLE_ALL
        base = os.path.join(self.dir, self.name)
        with open(os.path.join(base, "meta.json"), encoding="utf-8") as fh:
            self._meta = json.load(fh)
        self._image = ort.InferenceSession(os.path.join(base, "image.onnx"), opts, providers=["CPUExecutionProvider"])
        self._text = ort.InferenceSession(os.path.join(base, "text.onnx"), opts, providers=["CPUExecutionProvider"])
        from .tokenizer import Tokenizer

        self._tokenizer = Tokenizer(os.path.join(base, "tokenizer.json"), context_length=self._meta.get("context_length", 77))
        log.info("loaded %s (%s)", self.name, self._meta.get("revision", "unpinned"))

    @property
    def meta(self) -> dict:
        return dict(self._meta)

    @property
    def ready(self) -> bool:
        return self._image is not None and self._text is not None

    # ── encoding ───────────────────────────────────────────────────────────
    def encode_image(self, pixels: np.ndarray) -> np.ndarray:
        """Encodes one preprocessed image, returning a unit-length vector."""
        name = self._image.get_inputs()[0].name
        out = self._image.run(None, {name: pixels})[0]
        return _unit(out)[0]

    def encode_prompts(self, prompts: List[str], batch: int = 32) -> np.ndarray:
        """Encodes label prompts, returning unit-length rows."""
        name = self._text.get_inputs()[0].name
        chunks = []
        for i in range(0, len(prompts), batch):
            tokens = self._tokenizer.encode_batch(prompts[i : i + batch])
            chunks.append(self._text.run(None, {name: tokens})[0])
        return _unit(np.concatenate(chunks, axis=0))

    @property
    def logit_scale(self) -> float:
        return float(self._meta.get("logit_scale", 100.0))

    @property
    def image_size(self) -> int:
        return int(self._meta.get("image_size", 224))

    @property
    def lock(self) -> threading.Lock:
        """Held while a photo is encoded, so only one runs at a time."""
        return self._lock


def _unit(x: np.ndarray) -> np.ndarray:
    x = x.astype(np.float32, copy=False)
    norm = np.linalg.norm(x, axis=-1, keepdims=True)
    return x / np.clip(norm, 1e-8, None)


def softmax(x: np.ndarray) -> np.ndarray:
    x = x - np.max(x)
    e = np.exp(x)
    return e / np.sum(e)
