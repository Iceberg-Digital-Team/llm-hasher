# Running a shared detector queue on Railway

Run **one Go hasher** with its existing SQLite volume and vault key. The same
process handles tokenization, restoration and context deletion. Run each
DistilBERT detector as a separate private service from the same detector
branch. A batch is assigned to one available detector as a unit. Raw documents
are held in the caller's request while it waits. No external broker is needed.

## Deploy the detectors first

1. In the same Railway project and environment, [duplicate the existing detector](https://railway.com/changelog/2024-07-05-duplicate-services)
   twice. Use names such as `gliner-detector-2` and `gliner-detector-3`.
   Use one replica per service, preferably in the same region as the hasher.
   Keep public networking and serverless off. Do not copy the hasher's volume,
   vault key or client API token to a detector.
2. Check each detector's source. Use `Iceberg-Digital-Team/llm-hasher`,
   branch [codex/distilbert-detector](https://github.com/Iceberg-Digital-Team/llm-hasher/tree/codex/distilbert-detector),
   repository root, and the Dockerfile's own start command. Use the same
   detector revision and model on all services. The Go branch's detector
   Dockerfile builds a different image.
3. Set the following **detector** variables. Four threads and batch size eight
   are a starting point for this three-service setup. Keep the primary running
   while the other two start. If changing the primary's thread count, do so
   after the new services have received traffic successfully.

```dotenv
RAILWAY_DOCKERFILE_PATH=/deploy/gliner/Dockerfile
DETECTOR_MODEL=distilbert
PORT=8090
GLINER_CPU_THREADS=4
GLINER_BATCH_SIZE=8
```

4. Set `GLINER_API_TOKEN` on both copies to the same nonempty secret used by
   the primary and the hasher. Use the existing shared secret reference where
   available. [Sealed variables](https://docs.railway.com/variables#sealed-variables)
   are omitted during duplication. A blank token disables detector
   authentication. Never put the secret in a URL.
5. Set the [health check](https://docs.railway.com/deployments/healthchecks)
   to `/readyz`. Deploy, then check each service for
   `distilbert-v5-int8 ready on port 8090` and HTTP 200 on `/readyz`.
   Readiness checks do not verify credentials. From inside the private network
   use a synthetic authenticated `POST /detect/batch` to check for HTTP 200
   and the same request without credentials to check for HTTP 401.
   An example JSON body is
   `{"texts":["Alice Sample called.","Visit tomorrow."],"types":["PERSON_NAME"],"threshold":0.7}`.

## Connect the hasher

Use the root Dockerfile from the Go production branch
`codex/railway-production-v1.0.0` after merging the pool change. Confirm the
hasher's source branch before deploying. Keep the existing `GLINER_BASE_URL`
(primary), `GLINER_API_TOKEN`, hasher API token, vault key and volume unchanged.

Add the following variable **only on the Go hasher**. The example uses
[private Railway domains](https://docs.railway.com/networking/private-networking/how-it-works).
Substitute the actual names if they differ. Use service base URLs without
`/detect` or `/readyz`. Omit the primary from the list.

```dotenv
GLINER_EXTRA_URLS=http://gliner-detector-2.railway.internal:8090,http://gliner-detector-3.railway.internal:8090
```

For a gradual rollout start with just the second URL, check the logs below,
then add the third. A deploy without this variable uses only the primary.
The Railway config sets these defaults:

| Setting | Default | Scope |
| --- | --- | --- |
| `TOKENIZE_CAPACITY` | `8` | Total in-flight single and batch requests per Go process, including waiting, inference and vault writes |
| `GLINER_QUEUE_TIMEOUT` | `4s` | Maximum total wait for a detector per detection, shared across attempts |
| `server.tokenize_timeout` | `15s` | One HTTP request deadline, including queueing and any alternate dispatch |

With multiple targets the Go pool runs one inference per target. Three busy
detectors can leave room for up to five more requests. With one target, four
calls can be sent concurrently to preserve the previous single-service
behavior. Waiting inside that detector counts against the request deadline.
An upstream caller with several batches must still enforce its own total
deadline. The queue is in memory and scoped to one hasher process.

## Verify and roll back

- Check the hasher startup log for `detectors=3` and `capacity=8`.
  For a group of overlapping synthetic requests, check `detector_dispatch`
  and `gliner_request` for detector indices 1, 2 and 3, request IDs,
  `queue_wait_ms`, attempts and HTTP status. Check strict restoration and
  delete test contexts. Avoid logging documents, token mappings or secrets.
- A full hasher or expired queue wait returns 503 `service_busy`. Check
  `tokenize_rejected` for `capacity` or `queue_timeout`. A detector 429/503
  is reported as `detector_busy`. Compare these with 504s, caller fallback
  counts and p95 end-to-end times by operation.
- With multiple detectors, a refused connection or a 429/503 permits one
  alternate detection attempt under the same deadline. The entire tokenize
  operation is never replayed. Timeout, cancellation and invalid output
  do not trigger replay. A failing endpoint can enter a short cooldown
  (`detector_cooldown`). Hasher readiness requires at least one successful
  detector readiness probe. Always check individual services as well.
- To roll back routing, remove a bad URL from `GLINER_EXTRA_URLS` and
  redeploy the hasher before stopping that service. Remove the whole variable
  for primary-only operation. To restore immediate rejection at four requests,
  also set `TOKENIZE_CAPACITY=4` and `GLINER_QUEUE_TIMEOUT=0s` in primary-only
  mode. For a full rollback restore the previous Go deployment with its
  original settings. Preserve the volume and vault key throughout.
