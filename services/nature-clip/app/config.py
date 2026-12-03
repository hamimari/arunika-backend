"""Settings of the nature-clip service, all from the environment."""
import os

# Where the exported ONNX model and its tokenizer live inside the image.
MODEL_DIR = os.getenv("NATURE_CLIP_MODEL_DIR", "/models")
# "bioclip-2-int8" (default) or "bioclip-v1-int8": the evaluation (task 8.1)
# picks one on the real VPS and the deploy sets this.
MODEL_NAME = os.getenv("NATURE_CLIP_MODEL", "bioclip-2-int8")
# One photo at a time: the VPS has 2 vCPUs and Postgres and the Go API need
# them too. A second request waits rather than competing.
MAX_CONCURRENCY = int(os.getenv("NATURE_CLIP_CONCURRENCY", "1"))
# onnxruntime threads. More threads than the container's CPU share only adds
# contention.
THREADS = int(os.getenv("NATURE_CLIP_THREADS", "2"))
# Photos above this are refused rather than resized: the app already sends a
# prepared 1024 px JPEG.
MAX_IMAGE_BYTES = int(os.getenv("NATURE_CLIP_MAX_IMAGE_BYTES", str(6 * 1024 * 1024)))
# How many label sets to keep embedded. Two is enough for a deploy that
# overlaps with the previous label version.
LABEL_SETS_CACHED = int(os.getenv("NATURE_CLIP_LABEL_SETS", "2"))
