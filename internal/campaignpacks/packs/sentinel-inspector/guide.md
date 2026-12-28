# Sentinel Proof Inspector

## Product goal
Offline independent checker for portable proof packets.

## Runtime and user interface
Use Python 3 standard library only, SQLite when persistence is required, plain HTML/CSS/JavaScript served on loopback. No dependency downloads, external APIs, authentication claims, production/customer data, or external publication. Preserve the included MIT license. Primary deliverable app.py; keep README with installation, all workflow examples, test command, data directory, backup/restore and limitations. Use an accessible, practical responsive UI: heading, clear labels, keyboard navigation, actionable errors and visible results. All state goes into the explicitly provided database path, not the source directory. No secrets or generated archives committed.

## Interface contract
CLI: python3 -I app.py --db PATH OPERATION JSON_ARGUMENT. JSON-only stdout; error objects use an error field, no tracebacks for user mistakes. One process per call, preserving SQLite state between calls.
Web: python3 -I app.py --db PATH serve PORT, HTTP loopback GET / returns HTML with product title; POST /api/OPERATION takes JSON and returns the same JSON contract as CLI. Build real interactive controls for the named workflows, not a static demo. Return content type application/json for POST. Escape untrusted user data.

inspect takes schema=1, state=completed, tasks,total, artifacts array {path,content,sha256}, checks array {id,required,exit_code}, attempts array {task,ordinal}. Return verdict accepted/rejected/incomplete and reasons. Required artifact/check/attempt presence, checksum over UTF8 content, safe relative paths, unique paths/check IDs/attempt keys, every required check exits 0, tasks==total. Reject unknown schema, path traversal, duplicate attempts. UI supports JSON input and clear evidence. No source modifications/network. JSON result exit 0; CLI separate verify exit status optional.

## Ordered work
1. Implement data model and CLI API; make all independent functional checks pass.
2. Implement HTTP UI and functional API routes, error handling and accessibility. Keep all previous behavior.
3. Complete installation, backup/restore notes, demo examples and own regression tests; pass independent final archive-installed CLI and HTTP checks. Record limitations.

## Completion
All mandatory contracts pass from a fresh source archive; state persists across CLI process restarts; actual web endpoint passes independent HTTP checks; source has README, LICENSE and app.py; source package is scanned by Forge and available by digest. Keep app and fixtures small. No unverified claim of release, legal compliance, security certification or production integration.

## Browser acceptance and Docker installation

The independent Forge browser test uses actual Chromium form submissions for every operation in the contract. Include an accessible form with a select element id="forge-operation" whose option values are the operation names, a labeled textarea id="forge-input" accepting a JSON object, a submit button id="forge-submit", and a visible result element id="forge-result". On each submit clear its previous content immediately, send the selected operation and parsed input to the real HTTP API, and display the returned JSON in that result element. Use textContent, not HTML insertion. These controls may supplement more polished guided workflows. Every tested response must match the CLI contract, including structured errors.

The serve command defaults to 127.0.0.1. Honor environment variable FORGE_APP_HOST=0.0.0.0 for the isolated Docker deployment; use the specified database path and port. Do not add a Dockerfile or dependencies. Forge creates the deployment recipe around the verified source.
