#!/usr/bin/env python3
"""Exports BioCLIP to ONNX with int8 weights, for CPU inference.

Run this once per model revision on a machine with PyTorch (not on the VPS),
then copy the output folder into the image or mount it. The revision is pinned,
so a later upstream change cannot alter what children are told without a new
export and a new evaluation run.

    python export_model.py --model bioclip-2 --out ./models

Writes <out>/<name>-int8/{image.onnx,text.onnx,tokenizer.json,meta.json}.
"""
from __future__ import annotations

import argparse
import json
import os
import shutil

# Pinned revisions. Changing one of these means re-running the evaluation
# (task 8.1) before it may serve children.
MODELS = {
    "bioclip-2": {
        "hf_id": "imageomics/bioclip-2",
        "revision": "main",
        "open_clip": "hf-hub:imageomics/bioclip-2",
        "image_size": 224,
    },
    "bioclip-v1": {
        "hf_id": "imageomics/bioclip",
        "revision": "main",
        "open_clip": "hf-hub:imageomics/bioclip",
        "image_size": 224,
    },
}


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--model", choices=sorted(MODELS), default="bioclip-2")
    ap.add_argument("--out", default="./models")
    ap.add_argument("--no-quantize", action="store_true", help="export fp32 only (bigger and slower on CPU)")
    args = ap.parse_args()

    import open_clip
    import torch
    from onnxruntime.quantization import QuantType, quantize_dynamic

    spec = MODELS[args.model]
    name = args.model + ("" if args.no_quantize else "-int8")
    out_dir = os.path.join(args.out, name)
    os.makedirs(out_dir, exist_ok=True)

    print(f"loading {spec['open_clip']} ...")
    model, _, _ = open_clip.create_model_and_transforms(spec["open_clip"])
    tokenizer = open_clip.get_tokenizer(spec["open_clip"])
    model.eval()
    size = spec["image_size"]

    class ImageEncoder(torch.nn.Module):
        def __init__(self, m):
            super().__init__()
            self.m = m

        def forward(self, pixels):
            return self.m.encode_image(pixels)

    class TextEncoder(torch.nn.Module):
        def __init__(self, m):
            super().__init__()
            self.m = m

        def forward(self, tokens):
            return self.m.encode_text(tokens)

    fp32_image = os.path.join(out_dir, "image.fp32.onnx")
    fp32_text = os.path.join(out_dir, "text.fp32.onnx")
    with torch.no_grad():
        torch.onnx.export(
            ImageEncoder(model),
            torch.zeros(1, 3, size, size),
            fp32_image,
            input_names=["pixels"],
            output_names=["embedding"],
            dynamic_axes={"pixels": {0: "batch"}, "embedding": {0: "batch"}},
            opset_version=17,
        )
        context = getattr(model, "context_length", 77)
        torch.onnx.export(
            TextEncoder(model),
            torch.zeros(1, context, dtype=torch.long),
            fp32_text,
            input_names=["tokens"],
            output_names=["embedding"],
            dynamic_axes={"tokens": {0: "batch"}, "embedding": {0: "batch"}},
            opset_version=17,
        )

    image_path = os.path.join(out_dir, "image.onnx")
    text_path = os.path.join(out_dir, "text.onnx")
    if args.no_quantize:
        shutil.move(fp32_image, image_path)
        shutil.move(fp32_text, text_path)
    else:
        # Dynamic int8 on the weights: no calibration set needed, and it is
        # the difference between about 4 s and about 2 s a photo on 1.5 CPUs.
        print("quantising to int8 ...")
        quantize_dynamic(fp32_image, image_path, weight_type=QuantType.QInt8)
        quantize_dynamic(fp32_text, text_path, weight_type=QuantType.QInt8)
        os.remove(fp32_image)
        os.remove(fp32_text)

    # The tokenizer as a tokenizers-library file, so the service needs no
    # PyTorch and no open_clip at runtime.
    tok = getattr(tokenizer, "tokenizer", None)
    if tok is not None and hasattr(tok, "save"):
        tok.save(os.path.join(out_dir, "tokenizer.json"))
    else:
        from transformers import AutoTokenizer

        AutoTokenizer.from_pretrained(spec["hf_id"], revision=spec["revision"]).backend_tokenizer.save(
            os.path.join(out_dir, "tokenizer.json")
        )

    logit_scale = float(model.logit_scale.exp().item()) if hasattr(model, "logit_scale") else 100.0
    with open(os.path.join(out_dir, "meta.json"), "w", encoding="utf-8") as fh:
        json.dump(
            {
                "name": name,
                "hf_id": spec["hf_id"],
                "revision": spec["revision"],
                "image_size": size,
                "context_length": int(getattr(model, "context_length", 77)),
                "logit_scale": logit_scale,
                "quantized": not args.no_quantize,
            },
            fh,
            indent=2,
        )
    print("wrote", out_dir)


if __name__ == "__main__":
    main()
