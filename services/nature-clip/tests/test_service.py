"""What the service must do, and must not do."""
from __future__ import annotations

LABELS = {
    "version": "v1-3",
    "labels": [
        {"key": "gbif:1", "prompt": "a photo of Rosa canina, a flower", "scientific_name": "Rosa canina"},
        {"key": "Amanita muscaria", "prompt": "a photo of Amanita muscaria, a mushroom"},
        {"key": "group:insect", "prompt": "a photo of an insect"},
    ],
}


def test_health_reports_what_is_loaded(client):
    body = client.get("/health").json()
    assert body["ok"] is True
    assert body["concurrency"] == 1
    assert body["label_sets"] == []


def test_classify_without_the_label_set_asks_for_it(client, jpeg):
    res = client.post(
        "/classify",
        files={"image": ("photo.jpg", jpeg, "image/jpeg")},
        data={"labels_version": "v1-3", "group": "plant"},
    )
    assert res.status_code == 409
    assert res.json()["need_labels"] is True
    # Nothing was encoded: the photo is not classified against a set we do not
    # have, so the service can never answer with words of its own.
    assert client.stub.image_calls == 0


def test_labels_then_classify_answers_keys_and_scores(client, jpeg):
    put = client.post("/labels", json=LABELS)
    assert put.status_code == 200
    assert put.json()["labels"] == 3

    res = client.post(
        "/classify",
        files={"image": ("photo.jpg", jpeg, "image/jpeg")},
        data={"labels_version": "v1-3", "group": "plant", "top_k": "2"},
    )
    assert res.status_code == 200
    body = res.json()
    assert body["labels_version"] == "v1-3"
    assert len(body["results"]) == 2
    keys = {r["key"] for r in body["results"]}
    assert keys <= {"gbif:1", "Amanita muscaria", "group:insect"}
    scores = [r["score"] for r in body["results"]]
    assert scores == sorted(scores, reverse=True)
    assert all(0.0 <= s <= 1.0 for s in scores)
    # Only the keys the backend sent come back: no names, no free text.
    for r in body["results"]:
        assert set(r) == {"key", "score"}


def test_prompts_are_embedded_once_per_label_set(client, jpeg):
    client.post("/labels", json=LABELS)
    assert client.stub.prompt_calls == 1
    for _ in range(3):
        client.post(
            "/classify",
            files={"image": ("photo.jpg", jpeg, "image/jpeg")},
            data={"labels_version": "v1-3"},
        )
    assert client.stub.prompt_calls == 1, "a photo must not re-embed the labels"
    assert client.stub.image_calls == 3


def test_old_label_sets_are_dropped(client):
    for i in range(3):
        client.post("/labels", json={**LABELS, "version": f"v{i}"})
    versions = client.get("/health").json()["label_sets"]
    assert versions == ["v1", "v2"], "only the newest sets are kept"


def test_bad_input_is_refused(client):
    client.post("/labels", json=LABELS)
    # Not an image.
    res = client.post(
        "/classify",
        files={"image": ("photo.jpg", b"not-an-image", "image/jpeg")},
        data={"labels_version": "v1-3"},
    )
    assert res.status_code == 422
    # An empty label set.
    assert client.post("/labels", json={"version": "v9", "labels": []}).status_code == 422
    # A missing version.
    assert client.post("/labels", json={"labels": LABELS["labels"]}).status_code == 422


def test_image_size_limit(client, monkeypatch, jpeg):
    from app import config

    client.post("/labels", json=LABELS)
    monkeypatch.setattr(config, "MAX_IMAGE_BYTES", 10)
    res = client.post(
        "/classify",
        files={"image": ("photo.jpg", jpeg, "image/jpeg")},
        data={"labels_version": "v1-3"},
    )
    assert res.status_code == 413
