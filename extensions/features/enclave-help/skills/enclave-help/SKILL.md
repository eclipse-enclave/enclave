---
name: enclave-help
description: Answer questions about Enclave by reading the bundled documentation
allowed-tools: Read, Glob, Grep
---

# Enclave Help

Answer the user's question about Enclave by reading the relevant documentation
files bundled at `/usr/share/doc/enclave/`.

## Important context

You are running inside an Enclave container. Host-global configuration
(e.g. `~/.config/enclave/config.json`, network policies, secrets) lives on the
host filesystem and is not directly editable from inside the container.
When a question involves host-side configuration changes, explain what the
user needs to do on the host or via the `enclave` CLI rather than
attempting in-container file edits.

## Where to look

All paths are relative to `/usr/share/doc/enclave/`.

- `docs/README.md` maps topics to pages; start there.
- `extensions/tools/<tool>/README.md` documents each tool in the image.
- `extensions/features/<feature>/README.md` documents each feature in the image.

The docs are outside the workspace. If your file tools reject that path, read
them with shell commands (`cat`, `ls`, `grep`). In Theia, the alternative is
adding `/usr/share/doc/enclave` to the
`ai-features.workspaceFunctions.allowedExternalPaths` preference; if neither
works, tell the user to add it.

## Steps

1. Read `docs/README.md`, then the doc(s) most relevant to the question.
2. Synthesize a clear, concise answer from what you find.
3. If the docs don't cover the topic, say so explicitly.
