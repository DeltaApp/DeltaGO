import io
import os
import threading
from typing import Any

# Conservative defaults for a 3-vCPU host. Set these before importing
# numerical/ONNX libraries.
os.environ.setdefault("OMP_NUM_THREADS", "2")
os.environ.setdefault("OPENBLAS_NUM_THREADS", "1")
os.environ.setdefault("MKL_NUM_THREADS", "1")
os.environ.setdefault("NUMEXPR_NUM_THREADS", "1")

from fastapi import FastAPI, File, HTTPException, UploadFile
from PIL import Image, UnidentifiedImageError
from nudenet import NudeDetector

MAX_UPLOAD_BYTES = int(os.getenv("MAX_UPLOAD_BYTES", str(12 * 1024 * 1024)))
MAX_IMAGE_PIXELS = int(os.getenv("MAX_IMAGE_PIXELS", "25000000"))
THRESHOLD = float(os.getenv("NSFW_THRESHOLD", "0.55"))
INFERENCE_WAIT_SECONDS = float(os.getenv("INFERENCE_WAIT_SECONDS", "5"))
MAX_CONCURRENT_INFERENCES = max(1, int(os.getenv("MAX_CONCURRENT_INFERENCES", "1")))

# NudeNet returns body-part detections, not a universal NSFW probability.
EXPLICIT_LABELS = {
    "BUTTOCKS_EXPOSED",
    "FEMALE_BREAST_EXPOSED",
    "FEMALE_GENITALIA_EXPOSED",
    "MALE_GENITALIA_EXPOSED",
    "ANUS_EXPOSED",
}

Image.MAX_IMAGE_PIXELS = MAX_IMAGE_PIXELS
app = FastAPI(title="Local NSFW Image Detector", version="1.1.0")

# One model instance per process. A bounded semaphore prevents a burst of
# simultaneous inference from saturating a small CPU/RAM budget.
detector = NudeDetector()
inference_slots = threading.BoundedSemaphore(MAX_CONCURRENT_INFERENCES)


@app.get("/health")
def health() -> dict[str, str]:
    return {"status": "ok", "model": "NudeNet 320n", "device": "CPU"}


@app.post("/detect")
def detect(file: UploadFile = File(...)) -> dict[str, Any]:
    content_type = (file.content_type or "").lower()
    if content_type and not content_type.startswith("image/"):
        raise HTTPException(status_code=415, detail="Upload an image file")

    raw = file.file.read(MAX_UPLOAD_BYTES + 1)
    if not raw:
        raise HTTPException(status_code=400, detail="Empty upload")
    if len(raw) > MAX_UPLOAD_BYTES:
        raise HTTPException(status_code=413, detail="Image exceeds upload limit")

    try:
        with Image.open(io.BytesIO(raw)) as im:
            width, height = im.size
            if width * height > MAX_IMAGE_PIXELS:
                raise HTTPException(status_code=413, detail="Image dimensions too large")
            im.verify()
    except HTTPException:
        raise
    except (UnidentifiedImageError, OSError, Image.DecompressionBombError):
        raise HTTPException(status_code=400, detail="Invalid or unsupported image")

    if not inference_slots.acquire(timeout=INFERENCE_WAIT_SECONDS):
        raise HTTPException(status_code=429, detail="Detector busy; retry shortly")

    try:
        detections = detector.detect(raw)  # NudeNet accepts image bytes.
    except Exception:
        raise HTTPException(status_code=422, detail="Image could not be processed")
    finally:
        inference_slots.release()

    normalized = []
    explicit_hits = []
    for item in detections:
        label = str(item.get("class", "UNKNOWN"))
        score = float(item.get("score", 0.0))
        hit = {"class": label, "score": round(score, 5), "box": item.get("box")}
        normalized.append(hit)
        if label in EXPLICIT_LABELS and score >= THRESHOLD:
            explicit_hits.append(hit)

    max_explicit_score = max(
        (x["score"] for x in normalized if x["class"] in EXPLICIT_LABELS),
        default=0.0,
    )
    return {
        "filename": file.filename,
        "nsfw": bool(explicit_hits),
        "decision": "block" if explicit_hits else "allow",
        "threshold": THRESHOLD,
        "max_explicit_score": round(max_explicit_score, 5),
        "detections": normalized,
        "note": "Probabilistic body-part detection; no detections does not guarantee safety.",
    }
