# Delta NSFW scanner container

Private HTTP service used by Delta's authenticated `POST /v1/moderation/scan`
route. It uses NudeNet 320n with ONNX Runtime on CPU; no GPU, Ollama or remote
inference API is required.

## Endpoints

- `GET /health` — process/model health.
- `POST /detect` — multipart upload with field `file`.

The detector returns `nsfw`, `decision` (`allow` or `block`), a threshold,
maximum explicit-label score and detections. Delta Compose keeps this service
on its private default network and does not publish port 8090.

## Runtime limits

- One Uvicorn worker / one model instance.
- One concurrent inference.
- 12 MiB maximum image upload.
- 25 megapixel maximum image dimensions.
- 0.55 default detection threshold.
- 1.5 CPU core Compose limit.

These are operational defaults, not a universal safety guarantee. NudeNet
detects a limited set of exposed-body-part classes; an `allow` result does not
prove that an image is safe. Calibrate the threshold and test false positives
and false negatives for your policy. Review the NudeNet package license and
supply-chain dependencies before production use.

## Build and run independently

From the repository root:

```bash
docker build -t delta-nsfw-scanner ./nsfw-scanner
docker run --rm --cpus=1.5 -p 127.0.0.1:8090:8090 delta-nsfw-scanner
```

For the full Delta integration, use `docker compose up -d --build`; do not
publish the scanner port in a public deployment.
