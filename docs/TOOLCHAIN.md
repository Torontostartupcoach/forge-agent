# Runtime toolchain

## Verified versions (2026-12-27)

| Component | Pin | Evidence |
| --- | --- | --- |
| Go | 1.27.5 | Local build, test and vet; official [downloads](https://go.dev/dl/). |
| OpenCode | 2.6.7 | [Official MIT-licensed release](https://github.com/anomalyco/opencode/releases/tag/v2.6.7), released 2026-12-22. Archive digests are pinned in `internal/toolchain/opencode.sha256`. |
| Dex (optional) | 0.4.9 | [Pinned source](https://github.com/mhuang74/dex/tree/30061a362279385a9eba58be412a050a7e1b195c) with [MIT license](https://github.com/mhuang74/dex/blob/30061a362279385a9eba58be412a050a7e1b195c/LICENSE), Cargo.lock, author history and a successful local macOS ARM64 source build. |

Forge installs OpenCode separately from the host's existing CLI and configuration. The default tool directory is `.forge/tools` inside the checkout. Set `FORGE_TOOL_DIR` to choose another directory or `FORGE_OPENCODE_PATH` for an explicitly managed executable. The installer supports Darwin and Linux ARM64 and AMD64, verifies the archive digest before extracting, and checks an existing installation before reusing it. Initial local runtime verification was on Darwin ARM64.

## OpenCode 2 compatibility

The legacy harness used 1.18.32. The 2.6.7 CLI was downloaded, checksum-verified and probed with an isolated temporary home. Its run help exposes `--standalone`, `--archived`, `--format json`, `--model`, `--thinking` and `--session`. V2 uses the process working directory instead of the historical `--dir` flag. The old `--pure` flag is absent. V2 normally uses a shared background service, so each future worker will use the standalone mode and its own configuration and checkout. Archived sessions prevent scripted jobs from cluttering interactive sessions.

The adapter will set an explicit model and bounded permissions; V2 uses ordered action/resource/effect permission rules. External-directory access needs explicit denial, and broad auto-approval and unreviewed plugins are unsuitable for unattended execution. These controls and NDJSON event parsing will be tested in the executor phase. See the [migration guide](https://opencode.ai/docs/migrate-v1), [CLI docs](https://opencode.ai/docs/cli/commands) and [permissions docs](https://opencode.ai/docs/permissions/).

## Optional Dex installation

The original repository and release installer at `github.com/francescoalemanno/dex` are unavailable. The surviving mirror contains the original 0.4.9 commit and copyright notice (Francesco Alemanno, 2026). The original binary's release checksum/signature could not be recovered. The mirror's later untagged 0.5.0 commit is a third-party change and is not a verified official release.

With Rust and Cargo installed, the following builds the exact historical source with its locked dependencies into a Forge-owned directory:

```sh
cargo install --git https://github.com/mhuang74/dex \
  --rev 30061a362279385a9eba58be412a050a7e1b195c --locked \
  --root "$PWD/.forge/tools/dex-0.4.9"
FORGE_DEX_PATH="$PWD/.forge/tools/dex-0.4.9/bin/dex" ./.forge/bin/forge doctor --json
```

A clean source build returned `dex 0.4.9` and displayed its command help on macOS ARM64. Other platforms remain untested. Dex calls OpenCode with JSON and thinking flags and supplies V1-era configuration with broad permissions. Its execution and policy integration with V2 remain an optional adapter milestone. Forge distributes neither Dex source nor its executable.

## Updating the pins

1. Review upstream release notes, licensing, migration notes and available release SHA-256 digests.
2. Update the version and platform digests together, with the upstream release link.
3. Run the installer from a clean tool directory and run doctor and CI on supported platforms.
4. When the worker adapter exists, run event fixtures, permission and cancellation tests, and an approved bounded integration job before changing the supported pin.
5. Retain earlier version directories to support rollback. Pin changes are reviewed as ordinary pull requests.
