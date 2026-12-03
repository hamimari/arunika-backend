"""Turning an uploaded photo into the tensor the image encoder expects."""
from __future__ import annotations

import io

import numpy as np
from PIL import Image

# CLIP's normalisation, the same values the export used.
MEAN = np.array([0.48145466, 0.4578275, 0.40821073], dtype=np.float32)
STD = np.array([0.26862954, 0.26130258, 0.27577711], dtype=np.float32)


class BadImage(Exception):
    """The upload is not an image this service can read."""


def preprocess(data: bytes, size: int) -> np.ndarray:
    """Centre-crops to a square, resizes to size and normalises.

    Returns a (1, 3, size, size) float32 tensor.
    """
    try:
        img = Image.open(io.BytesIO(data))
        img = img.convert("RGB")
    except Exception as exc:  # Pillow raises several types
        raise BadImage(str(exc)) from exc
    w, h = img.size
    if w < 32 or h < 32:
        raise BadImage("image is too small")
    side = min(w, h)
    left, top = (w - side) // 2, (h - side) // 2
    img = img.resize((size, size), Image.BICUBIC, box=(left, top, left + side, top + side))
    arr = np.asarray(img, dtype=np.float32) / 255.0
    arr = (arr - MEAN) / STD
    return np.transpose(arr, (2, 0, 1))[None, ...].astype(np.float32)
