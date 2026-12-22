# floo

[Floo](https://getfloo.com) access for building and running production web
apps with your agent: hosting, Postgres, auth, scheduled jobs, and storage,
managed through Floo's remote MCP server. Opt-in (disabled by default).

**Priority**: 50

## Installation

Nothing is installed into the image. Floo is a remote MCP server
(`https://api.getfloo.com/mcp`, Streamable HTTP); this feature only declares
the credential and the network access below, so enabling it does not add
packages. Enable it with `"features": ["+floo"]` or `--features +floo`.

## Auth

`FLOO_KEY` is resolved from the host environment, the layered secrets files,
or the persisted env store, and injected as an env var. With the gateway
enabled, the container sees a placeholder and the gateway substitutes the
real key only in the `Authorization` header of requests to
`api.getfloo.com`, which this feature also adds to the session allowlist.
Get a key from your Floo account; see the
[Floo MCP docs](https://getfloo.com/docs/guides/mcp).

Reference the env var in your tool's MCP configuration rather than pasting
the key itself, so the placeholder is expanded at runtime and no key value
is saved into a config file. For Claude Code (`.mcp.json`):

```json
{
  "mcpServers": {
    "floo": {
      "type": "http",
      "url": "https://api.getfloo.com/mcp",
      "headers": { "Authorization": "Bearer ${FLOO_KEY}" }
    }
  }
}
```

For Codex (`config.toml`):

```toml
[mcp_servers.floo]
url = "https://api.getfloo.com/mcp"
bearer_token_env_var = "FLOO_KEY"
```

Other tools take the same endpoint and an `Authorization: Bearer` header
built from `FLOO_KEY`; see their MCP configuration docs.
