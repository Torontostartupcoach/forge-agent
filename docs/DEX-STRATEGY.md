# Dex maintenance decision — December 27, 2026

The original Francesco Alemanno GitHub repository returns 404, and the surviving [mhuang74/dex mirror](https://github.com/mhuang74/dex) has no published releases. Its last visible code commit is [2e3c8e6](https://github.com/mhuang74/dex/commit/2e3c8e63b777dd91061963c1e61fdc3de0603460), dated June 4, 2026, adding resumed reviews. The original [0.4.9 commit](https://github.com/mhuang74/dex/tree/30061a362279385a9eba58be412a050a7e1b195c) is independently buildable and carries an [MIT license](https://github.com/mhuang74/dex/blob/30061a362279385a9eba58be412a050a7e1b195c/LICENSE). The mirror's lack of releases and unavailable original repository are evidence of uncertain support, not proof the author abandoned all development.

| Approach | Benefits | Ongoing cost |
| --- | --- | --- |
| Maintain a standalone Dex fork | Preserve existing Rust CLI, familiar workflow and support for Dex users | Own Rust dependencies, security updates, releases, upstream research and compatibility with every coding CLI |
| Embed Dex source in Forge | Keep exact historical implementation of some workflow steps | Mix Rust and Go runtimes or carry an FFI/build boundary; duplicate job state and verification responsibilities |
| Implement the workflow directly in Forge | One queue, state machine, checkpoint, budget and evidence contract; OpenCode adapters remain replaceable | Implement and test the plan/group/repair/review workflow ourselves |

**Recommended direction:** build the core loop natively in Forge. Phase 2 already stores approved task groups, explicit verification commands and budgets. Phase 3 adds fenced workers, Phase 4 the iterative implementation and proof loop, and Phase 5 the OpenCode 2 adapter. This covers the workflow that made Dex useful without making another runtime the authority over checkpoints or job state.

Keep the optional, pinned Dex 0.4.9 install available for legacy workflows. Do not create a new fork or embed Rust solely to make Forge work. If independent demand for the Dex CLI emerges, a separate MIT fork is viable using the verified source and preserved copyright/license notices. Any copied implementation would retain the required MIT notice; Forge can develop its own implementation of the workflow without copying source. Before any future Dex adapter is enabled, test OpenCode V2 standalone mode, ordered permissions, event parsing, cancellation and credentials under Forge's boundaries. The compatibility work remains optional and does not delay the core loop.
