# Security reporting

Report suspected vulnerabilities privately through the repository's [Security advisories](https://github.com/Torontostartupcoach/forge-agent/security/advisories/new). If private reporting is unavailable, open a GitHub issue requesting a private channel without including sensitive reproduction details.

Include the Forge version, affected component, reproduction steps using a disposable repository, expected behavior and impact. Redact credentials, private repositories, source and model prompts before sharing evidence.

Forge v0.1.0 is designed for a single trusted operator and trusted approved repositories. The controller has loopback-only operator access in the provided Compose deployment, worker lanes are separate non-root containers with scoped lease credentials, and execution is bounded by approved plans. A malicious repository command within a trusted worker has that worker's local container privileges; do not grant Forge access to production secrets, host Docker socket or unreviewed verification commands.
