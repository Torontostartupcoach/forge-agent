# Run Forge with included free OpenCode models

Forge controls the approved task queue, isolated Git checkout, bounded execution, independent verification, retries, checkpoints and proof. OpenCode implements the approved code changes. The native free lane uses OpenCode's signed-out included models and requires no provider API key.

## Start the free lane

Install Forge and the checksum-pinned OpenCode release using the [README](../README.md). Start the controller from the Forge checkout:

```sh
export FORGE_MODEL=opencode/deepseek-v4.1-flash-free
export FORGE_FREE_MAX_STEPS=4
./.forge/bin/forge serve --opencode
```

The exact model must be on the registered repository's allowlist and in each approved plan. Forge checks the current [model catalog](https://models.dev/) for tool capability and zero input, output and cache pricing when loading the route and before each attempt. Other included `opencode/*-free` routes can be configured if they pass those checks. Availability may change; unavailable routes stop without automatic paid fallback. OpenCode's [included free models](https://opencode.ai/docs/console/models/) run through the native CLI as required by its [inference documentation](https://opencode.ai/docs/console/api/inference).

In a separate shell using the same data directory, follow the [queue guide](QUEUE.md) to register a trusted synthetic Git repository, including `"models": ["opencode/deepseek-v4.1-flash-free"]`. Submit this example plan with the real repository ID, approved base SHA and task/check appropriate to that repository:

```json
{
  "idempotency_key": "free-coding-example-001",
  "priority": 0,
  "plan": {
    "repository_id": "<repository-id>",
    "base_sha": "<full-commit-sha>",
    "approved": true,
    "live_execution": true,
    "model": "opencode/deepseek-v4.1-flash-free",
    "budget": {
      "max_attempts": 2,
      "max_requests": 6,
      "max_tokens": 1000000,
      "max_spend_micros": 0,
      "max_seconds": 150
    },
    "tasks": [{
      "id": "fix-addition",
      "instructions": "Fix the add function in mathops.py to return the sum of its arguments.",
      "verify": [["python3", "-B", "-c", "from mathops import add; assert add(2,3)==5; assert add(-2,3)==1"]]
    }]
  }
}
```

```sh
./.forge/bin/forge submit plan.json
./.forge/bin/forge status <job-id>
./.forge/bin/forge logs <job-id>
./.forge/bin/forge proof <job-id>
```

The worker reserves an allowance for up to the configured number of model steps (1–16), bounded by the plan's remaining request and token limits. It conservatively reserves the catalog context and configured output allowance per step. Reported input/cache and output/reasoning tokens are settled afterward; unused reservations are released. Native request counts represent observed OpenCode model steps; provider-internal HTTP retries are not exposed. Nonzero cost, incomplete usage or exhausted budgets block the job. The plan's duration bounds the worker process. Forge supplies an isolated signed-out configuration, disables background model agents, restricts provider and tool use, and independently runs approved checks before creating a commit. Model access is limited to the selected free route.

## Observed live result

On December 27, 2026, the native DeepSeek V4.1 Flash Free route fixed an incorrect addition function in a disposable Git repository. Forge verified both positive and negative inputs, created a commit and exported the checkpoint, diff and proof. The original checkout was unchanged.

| Metric | Observed |
| --- | ---: |
| Completed tasks | 1 |
| Attempts | 1 |
| OpenCode model steps | 3 |
| Input tokens (including cache) | 7,314 |
| Output tokens (including reasoning) | 286 |
| Reported spend (USD) | $0.00 |
| Outstanding usage reservations | 0 |

The live smoke establishes real coding and verification at zero reported cost. Phase 7 validated the [isolated Docker deployment](DOCKER.md), including another actual free-model smoke and proof persistence. A full-day soak is the remaining continuous-operation gate.

## Optional compatible providers

For separately approved API-compatible routes, configure `FORGE_MODEL` with the exact provider/model, `FORGE_MODEL_ENDPOINT` with the HTTPS inference base URL, `FORGE_MODEL_CONTEXT_TOKENS`, `FORGE_MODEL_OUTPUT_TOKENS`, `FORGE_MODEL_INPUT_MICROS_PER_MILLION`, `FORGE_MODEL_OUTPUT_MICROS_PER_MILLION`, and `FORGE_MODEL_PRICE_SOURCE`. Supply credentials only as worker runtime secrets via `FORGE_MODEL_API_KEY` or an owner-only `FORGE_MODEL_KEY_FILE`. The metering gateway reserves each actual upstream HTTP request and settles usage from JSON or streaming responses. The gateway does not accept included OpenCode free models. Its secret is never passed to the coding subprocess.

## Local trust boundary

Use trusted synthetic repositories and verification commands during this phase. OpenCode runs in an isolated checkout with a restricted tool policy and private configuration, while Forge executes explicitly approved checks under the local Forge user's OS privileges. The [Docker deployment](DOCKER.md) provides separate controller and worker containers. The worker creates local commits and proof; publication and merges require a separate operator action. See [verification](VERIFICATION.md) for artifact retrieval and [worker controls](WORKERS.md) for pause, cancellation and recovery.
