---
name: floo
description: Build and run production web apps on Floo through its MCP server
---

# Floo

Floo runs production web apps for agents: hosting, Postgres, auth, scheduled
jobs, and storage, managed through its remote MCP server at
`https://api.getfloo.com/mcp` (Streamable HTTP). Use the Floo MCP tools when
the user asks to deploy or run an app, provision a database, add sign-in,
schedule a job, or store files. Docs: https://getfloo.com/docs/guides/mcp

## Access inside Enclave

The opt-in `floo` feature supplies the credential: `FLOO_KEY` is injected as
an env var (a gateway placeholder; the real key is substituted only in the
`Authorization` header of requests to `api.getfloo.com`), and that host is on
the session allowlist. Never print, commit, or paste the value of `FLOO_KEY`
into a config file; reference the env var so it expands at runtime.

If no Floo MCP tools are available in this session, the server is probably
not configured for this tool yet. Tell the user to enable the feature
(`--features +floo`, with `FLOO_KEY` set on the host) and add the MCP server
to their tool configuration, as shown in the feature README
(`extensions/features/floo/README.md` in the Enclave repository).
