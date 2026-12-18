# DistilBERT detector trial

This branch builds the private detector service with the
[pii-distilbert-v5 INT8 model](https://huggingface.co/ChadTollison/pii-distilbert-v5/tree/65dff25ab51fd09349796ef93223d0f88e9a8951).
The Docker build verifies the model, tokenizer, configuration, and model card
against the SHA-256 values in `model.json`. Inference runs offline on the CPU.

## Railway

Build `gliner-detector` from the repository root
with `RAILWAY_DOCKERFILE_PATH=/deploy/gliner/Dockerfile`. Keep the existing
private service address and matching `GLINER_API_TOKEN`. The image selects
DistilBERT and accepts the existing detector service settings.

| Setting | Trial value |
| --- | --- |
| `PORT` | `8090` |
| `GLINER_CPU_THREADS` | `8` |
| `GLINER_BATCH_SIZE` | `8` |
| Health check | `/readyz` |

The new process loads the model before listening. Verify `distilbert-v5-int8
ready on port 8090` and HTTP 200 on `/readyz`. The detector log field
`model=distilbert-v5-int8` distinguishes these requests from earlier runs.
To roll back, restore the previous source branch on the same detector service
and redeploy. The hasher keeps its existing vault and detector URL.

The transcript rules run in the detector. The accompanying phone boundary fix
is in the Go service. Build the Go service separately with the root Dockerfile
to preserve the separator between a phone token and a following name or word.
No model download or configuration change is required for the Go service.

## Masking behavior

The Go hasher handles structured values first. The detector scores names,
addresses, dates of birth, passports and national IDs using overlapping
256-token windows with 64 tokens of overlap. It selects the most central
prediction at each offset and assigns whole-word labels before mapping
character offsets to UTF-8 bytes. English birth-date cues and adjacent UK
postcodes help complete partial spans.

For the compact shared transcript used by Zoom Phone and WhatsApp, the
detector masks speaker labels and uses their names to find additional mentions
in speech. Go still handles phone numbers and emails first. The detector keeps
JSON escapes and the blank ranges reserved by Go outside its replacements.
Exact role labels such as Caller and Agent remain readable for attribution.
A label that also contains a name is still masked.

The detector indexes selected name, address and identifier predictions once
per document. It checks repeated phrases in either direction, including
mentions before the original match. It uses word boundaries and additional
context for ambiguous single names. No speaker dictionary survives the
request or crosses between documents in a batch. The rules reuse existing
predictions and add no second model pass.

Evaluate coverage and extra spans on labeled examples separately from request
success and latency. The model uses a broad ID category and is trained on
synthetic data. See the bundled model card for training data attribution and
language coverage.

## Diagnose detector latency

Match the hasher's `request_id` (also returned as `X-Request-ID`) with
`gliner_detection` in the detector logs. One hasher request can produce multiple
detector records if it falls back to individual calls.

- `queue_wait_ms` measures the wait for the model lock.
- `inference_ms` measures the batch model call, including chunk processing.
- `total_ms` measures detector handling through the response write. The hasher
  records end-to-end `duration_ms` in `request` and the detector round trip in
  `gliner_request`. A `gliner_request` status of 0 means no HTTP response
  headers were received.
- `outcome=client_disconnected` means socket I/O failed after the client
  disconnected. `attempted_http_status` shows the response the detector tried to
  send, if any. `outcome=capacity_reached` identifies an admission rejection.
- `outcome=client_disconnected_before_inference` means a queued request had
  already lost its connection when it acquired the model lock. The detector
  skips inference and logs `queue_wait_ms` with a null `inference_ms`.
- `outcome=client_disconnected_during_inference` means the detector observed a
  disconnect at an encoder minibatch boundary and stopped processing that request.
  `inference_ms` includes the work already performed. An encoder call in progress
  runs to completion before the next disconnect check.

The detector records the document and character counts, timings and statuses.
It does not include transcript text, prompts, entities or tokens.

## Detection compatibility

The detector returns UTF-8 byte spans. The Go service validates those spans and
continues to run the existing regex rules and vault code. The confidence threshold
starts at the existing 0.7 for comparison. Compare thresholds separately for each model.

The hasher's `/v1/tokenize/batch` groups contextual detection for up to 16 texts
in one private `/detect/batch` call. DistilBERT batches windows across those texts
and returns one result list per text in input order.

A batch starting with Uzair's compact transcript keeps that first document
in its own ONNX inference group. This preserves the same window boundaries
and INT8 input as a standalone transcript. The other fields still share an
inference group. The HTTP response keeps the original document order.
Roll this change out to all detectors before switching Uzair to combined
summary or purpose and risk batches. For a release that also corrects token
boundaries, update the Go hasher first. The Go service keeps phone separators
in the input and marks tokens touching adjacent text with `⟦…⟧`. The detector
continues to return exact source spans in UTF-8 bytes. Keep delimiters out of
the spans and avoid expanding a match into neighbouring words.

The public hasher response
and per-item vault transactions stay the same. With an older detector that
returns HTTP 404 for the batch route, the hasher still uses individual `/detect`
calls. Deploying the detector first allows both versions of the hasher to work.

Regex matches are replaced with spaces before contextual detection to preserve
byte offsets. Inputs with only whitespace left after this pass skip the detector.
Explicitly labeled passport numbers, national ID numbers and formatted SSNs can
be found by regex. The contextual detector still handles other forms of those types.

## Library and standalone server

The Go library exposes `hasher.WithGLiNER(baseURL)`. The standalone server accepts
`detector: gliner` and `gliner_url`. The bundled config reads the URL from
`GLINER_BASE_URL`. Use `detector: ollama` to select Ollama. An unavailable selected detector
fails tokenization without returning a partially masked response.
