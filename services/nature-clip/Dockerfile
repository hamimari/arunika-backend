# nature-clip runs the exported ONNX model on CPU. The model is not downloaded
# at build or at run time: it is exported beforehand with export_model.py and
# copied in (or mounted), so a deploy can never pick up a different revision
# than the one the evaluation measured.
FROM python:3.12-slim

ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    NATURE_CLIP_MODEL_DIR=/models

WORKDIR /srv

RUN apt-get update \
 && apt-get install -y --no-install-recommends curl \
 && rm -rf /var/lib/apt/lists/*

COPY requirements.txt ./
RUN pip install --no-cache-dir -r requirements.txt

COPY app ./app

# The exported model folder: build with
#   docker build --build-arg MODEL_SRC=./models ...
# or mount /models in compose. The folder is expected to hold
# <model>/{image.onnx,text.onnx,tokenizer.json,meta.json}.
ARG MODEL_SRC=models
COPY ${MODEL_SRC}/ /models/

# No root, no shell tools it does not need, and nothing writable: the service
# keeps no photo and writes no file.
RUN useradd --no-create-home --shell /usr/sbin/nologin clip && chown -R clip:clip /srv
USER clip

EXPOSE 8000
HEALTHCHECK --interval=30s --timeout=5s --start-period=90s --retries=3 \
  CMD curl -fsS http://127.0.0.1:8000/health | grep -q '"ok":true'

# One worker: the model is loaded once and one photo is encoded at a time.
CMD ["uvicorn", "app.main:app", "--host", "0.0.0.0", "--port", "8000", "--workers", "1"]
