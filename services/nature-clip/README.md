# nature-clip

The self-hosted recognition service behind Tanya Alam. It classifies a photo
against the label set the backend pushes and answers with keys and scores. It
names nothing itself: every word a child hears comes from the reviewed library
in the backend (see `nature/content.go`).

It listens on the internal Docker network only. Its one client is the Go
adapter in `nature/bioclip.go`.

## Endpoints

| Method | Path        | What it does                                                        |
| ------ | ----------- | ------------------------------------------------------------------- |
| `GET`  | `/health`   | Whether the model is loaded, its pinned revision, the embedded sets |
| `POST` | `/labels`   | Embeds a label set (`{version, labels[]}`); the backend pushes it   |
| `POST` | `/classify` | One photo against one label set; `409` asks for the set first       |

`/classify` takes multipart `image`, `labels_version`, `group` (a hint only)
and `top_k`. A `409` with `{"need_labels": true}` means the version is not
embedded here, which is how the adapter knows to push it and try again.

## Exporting the model

The image holds no PyTorch. Export on a build machine, then copy the folder in:

```sh
pip install -r requirements-export.txt
python export_model.py --model bioclip-2 --out ./models     # or --model bioclip-v1
docker build --build-arg MODEL_SRC=./models -t arunika/nature-clip .
```

Each export writes `models/<name>-int8/{image.onnx,text.onnx,tokenizer.json,meta.json}`.
`meta.json` records the pinned Hugging Face revision, the image size, the
context length and the logit scale, so the service never guesses them.

Changing the revision or the model means re-running the evaluation (task 8.1 of
the Tanya Alam plan) before it may serve children: dangerous missed must be 0.

## Why it is shaped this way

The VPS has 2 vCPUs and 8 GB, shared with Postgres, Redis, the Go API and the
backoffice. RAM is not the constraint; the CPUs are. So:

- the model is exported to ONNX with **int8 weights** (about 2 s a photo
  instead of about 4 s);
- the container is capped at `mem_limit: 2g` and `cpus: 1.5` in compose;
- **one photo at a time** (`NATURE_CLIP_CONCURRENCY=1`), and a second request
  waits at most 3 s and then gets `503`. A fast refusal is better than a queue:
  the adapter falls back inside its own 5 s budget and the child still gets a
  reviewed group answer.

Text embeddings are the expensive half and are computed once per label set,
which only changes when a species goes live or comes down.

## Local run

```sh
pip install -r requirements-dev.txt
NATURE_CLIP_MODEL_DIR=./models uvicorn app.main:app --port 8000
pytest                      # the tests stub the model, so no export is needed
```
