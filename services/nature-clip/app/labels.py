"""The label set the service classifies against.

The backend owns the set: it is built from the live species library and pushed
whenever it changes. The service embeds each prompt once and keeps the matrix,
because embedding is the expensive half and the set rarely changes.
"""
from __future__ import annotations

import logging
import threading
from collections import OrderedDict
from typing import Dict, List, Optional

from .model import Encoded, Model

log = logging.getLogger(__name__)


class LabelStore:
    """Embedded label sets, newest kept, oldest dropped."""

    def __init__(self, model: Model, keep: int = 2) -> None:
        self._model = model
        self._keep = max(1, keep)
        self._lock = threading.Lock()
        self._sets: "OrderedDict[str, Encoded]" = OrderedDict()

    def get(self, version: str) -> Optional[Encoded]:
        with self._lock:
            enc = self._sets.get(version)
            if enc is not None:
                self._sets.move_to_end(version)
            return enc

    def put(self, version: str, labels: List[Dict]) -> Encoded:
        """Embeds a label set and keeps it under version."""
        keys = [str(l["key"]) for l in labels]
        prompts = [str(l.get("prompt") or l.get("scientific_name") or l["key"]) for l in labels]
        with self._model.lock:
            matrix = self._model.encode_prompts(prompts)
        enc = Encoded(version=version, keys=keys, matrix=matrix)
        with self._lock:
            self._sets[version] = enc
            self._sets.move_to_end(version)
            while len(self._sets) > self._keep:
                dropped, _ = self._sets.popitem(last=False)
                log.info("dropped label set %s", dropped)
        log.info("embedded label set %s (%d labels)", version, len(keys))
        return enc

    @property
    def versions(self) -> List[str]:
        with self._lock:
            return list(self._sets.keys())
