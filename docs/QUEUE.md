# Durable queue and approved intake

Forge Phase 2 persists the repository registry, immutable approved plans, job state and audit events in SQLite. It uses the pure-Go SQLite driver modernc.org/sqlite v1.64.0, with foreign keys, WAL, a busy timeout and immediate write transactions. The first migration also creates lease, attempt and proof metadata tables for the worker phases. There is a unique active lease constraint per canonical repository and per job.

Build Forge using the README. The [operator dashboard](DASHBOARD.md) provides the same approved intake, queue controls and read-only evidence access in a browser. Run commands from the repository checkout, or set `FORGE_DATA_DIR` to one dedicated durable directory. It defaults to `./data`. The database is `forge.sqlite`; SQLite may also create WAL and shared-memory sidecars. Keep all files together, use a SQLite-aware backup, and stop the API before copying a database directory. Local CLI commands operate through the same services as the authenticated API.

## Register a repository

Create a trusted local Git checkout with a committed branch, or use a public HTTPS Git URL. Private HTTPS credentials and remote SSH transport will be addressed with the worker credential design. Source paths must be absolute repository roots. Local linked worktrees share a canonical Git common directory; recognized HTTPS origins and standard GitHub SSH origins share a canonical remote identity.

Save a repository registration JSON outside the checkout:

```json
{
  "source": "/absolute/path/to/trusted-repo",
  "ref": "refs/heads/main",
  "models": ["openrouter/z-ai/glm-5"]
}
```

```sh
./.forge/bin/forge repo add repository.json
```

Record the returned repository ID. A repeated identical registration returns the original record. Changes to the registered source/ref/model allowlist conflict; approval revisions and management will be added with the operator controls.

## Submit an approved plan

Get the full commit SHA of the approved ref. Save the following example as `plan.json`, substituting the actual repository ID and SHA. The operator's explicit approval covers the exact instructions, verification argument arrays, model route, priority and budgets.

```json
{
  "idempotency_key": "example-job-001",
  "priority": 0,
  "plan": {
    "repository_id": "<repository-id>",
    "base_sha": "<full-commit-sha>",
    "approved": true,
    "model": "openrouter/z-ai/glm-5",
    "budget": {
      "max_attempts": 2,
      "max_requests": 10,
      "max_tokens": 50000,
      "max_spend_micros": 0,
      "max_seconds": 600
    },
    "tasks": [
      {
        "id": "add-test",
        "instructions": "Add a unit test for the existing parser.",
        "verify": [["go", "test", "./..."]]
      }
    ]
  }
}
```

```sh
./.forge/bin/forge submit plan.json
./.forge/bin/forge jobs list
./.forge/bin/forge status <job-id>
```

A new job requires a full lowercase SHA matching the registered local or publicly advertised remote ref tip at intake. Forge computes the SHA-256 of the normalized approved plan and verifies it when reading jobs. Exact retries using the same idempotency key return the original job even if the branch advances. Reusing a key with a changed approval or priority is rejected. The plan and job approval columns are protected from updates at the database level. Spend is in millionths of USD; zero expresses a zero-spend cap. Requests, attempts, tokens and duration must have finite positive limits. Workers enforce these caps. A plan requires `live_execution: true` and an exact approved route to run with OpenCode. See [OpenCode execution](OPENCODE.md) and [native workers](WORKERS.md) for the explicit execution modes.

## Authenticated local HTTP API

```sh
./.forge/bin/forge serve
```

Default bind: 127.0.0.1:8090. On first startup, Forge creates a random operator bearer credential in `FORGE_DATA_DIR/operator.token` with owner-only permissions. Every endpoint requires `Authorization: Bearer <token>`. Read the file only into your client, and keep it outside Git. Stop the API with Ctrl-C. The CLI can still submit and read jobs concurrently through SQLite.

| Method | Endpoint |
| --- | --- |
| GET | /v1/health |
| POST | /v1/repositories |
| POST | /v1/jobs |
| GET | /v1/jobs |
| GET | /v1/jobs/{id} |

The POST endpoints accept the same JSON objects as the CLI. Responses are JSON, with 400 for invalid input, 401 for missing/incorrect authentication, 404 for unknown IDs and 409 for conflicting approval/idempotency. Request bodies are bounded to 1 MiB, unknown fields rejected and errors avoid echoing confidential input. Forge's server is a single-operator loopback service. CLI access requires local access to the data directory. Phase 3 adds authenticated queue controls and an explicitly enabled simulation scheduler. See [native workers and recovery](WORKERS.md) and [Phase 4 proof](VERIFICATION.md) for verified simulation approval, evidence retrieval and safety boundaries.

## Verification

Run `./scripts/verify.sh` and `go test -race ./...`. Synthetic Git fixtures exercise exact approvals, invalid inputs, immutable plans, duplicate submissions from multiple independent database connections, illegal/stale state transitions, one active repository lease and reopening the database.
