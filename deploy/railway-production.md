# Railway production deployment for v0.3.0

Deploy the services in the Railway production environment that hosts Uzair.
Use this branch from the Iceberg fork as the GitHub source for both services.
Use the repository root as the build context. Create the detector first.

| Service | Variables | Healthcheck |
| --- | --- | --- |
| `gliner-detector` | `RAILWAY_DOCKERFILE_PATH=/deploy/gliner/Dockerfile`, `PORT=8090`, `GLINER_CPU_THREADS=8`, `GLINER_BATCH_SIZE=8` | `/readyz` |
| `llm-hasher-gliner` | `PORT=8080`, `GLINER_BASE_URL=http://${{gliner-detector.RAILWAY_PRIVATE_DOMAIN}}:8090`, `VAULT_KEY`, `RAILWAY_RUN_UID=0` | `/readyz` |

Use Railway private networking for both services. Attach a volume at
`/app/data` to the hasher and use one replica. The detector loads its bundled
model and requires no volume. Use a dedicated 32-byte hex production vault
key and keep it stable across redeploys. The Railway volume is mounted as root,
so the hasher uses Railway's documented run UID setting for write access.

The hasher listens on IPv4 and IPv6 and checks the detector at startup through
its readiness endpoint. Its default context TTL is 10 minutes and it sweeps
expired records every minute.

Verify readiness and tokenize/strict detokenize with synthetic input before
connecting Uzair. Delete the smoke-test context after verifying the round trip.
