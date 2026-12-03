"""The exported tokenizer, read from the tokenizer.json the export writes.

Only encoding is needed, and only for prompts the backend sends, which are
built in Go from reviewed wording.
"""
from __future__ import annotations

from typing import List

import numpy as np


class Tokenizer:
    def __init__(self, path: str, context_length: int = 77) -> None:
        from tokenizers import Tokenizer as HFTokenizer

        self._tok = HFTokenizer.from_file(path)
        self.context_length = context_length

    def encode_batch(self, texts: List[str]) -> np.ndarray:
        """Returns int64 token ids, padded and truncated to the context length."""
        out = np.zeros((len(texts), self.context_length), dtype=np.int64)
        for row, enc in enumerate(self._tok.encode_batch(texts)):
            ids = enc.ids[: self.context_length]
            out[row, : len(ids)] = ids
        return out
