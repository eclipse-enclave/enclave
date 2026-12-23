# Credentials and providers

How tool and feature specs declare secrets, how the gateway injects them as HTTP
headers, and how Enclave detects a login (`providers`). Tools may declare all of
it, features all but `providers`. For how users supply credentials, see
[Authentication and secrets](../auth.md).

A spec with `schemaVersion: "3"` declares each credential in
[capabilities](#credentials-in-a-v3-spec), one with `schemaVersion: "1"` in the
[`credentials` and `network` fields](#credentials-in-a-v1-spec). Both load to
the same result, and the sections after them apply to both.

## Credentials in a v3 spec

A credential is a `credential@1`. Every `inject` domain must also be in
`runtime.allow` of the [network policy](spec-reference.md#network-policy),
written the same way. The policy can list more hosts.

```yaml
capabilities:
  - type: com.docker.sandbox/credential@1
    optional: true
    config:
      service: example-api-key
      phase: runtime
      apiKey:
        name: EXAMPLE_API_KEY
        proxyManaged: true
        inject:
          - { domain: api.example.com, header: authorization, format: "Bearer %s" }
          - { domain: "*.example.net", header: authorization, format: "Bearer %s" }
  - type: com.docker.sandbox/network-policy@1
    config:
      runtime:
        allow: [api.example.com, "*.example.net", docs.example.com]
```

| Field | Meaning |
|-------|---------|
| `service` | The service id, for example in `providers[].credentials` |
| `apiKey.name` | The variable. Enclave reads the value from it on the host and sets the placeholder in it in the container |
| `apiKey.inject[].domain` | A host that receives the credential |
| `apiKey.inject[].header`, `format` | The header it goes into, and a format with `%s`. Without `format`, the header is the raw value |

> [!WARNING]
> The key can reach more hosts than you wrote. `api.example.com` also releases
> it to every subdomain of that host. `*.example.net` releases it to subdomains
> of any depth, such as `a.b.example.net`, where v3 allows only one label. It
> does not release it to `example.net` itself. List only domains whose
> subdomains you all trust with the key.

A spec can declare several credentials, also for the same host. Not supported,
and therefore load errors:

- `optional: false`, `phase: install`, `oauth`, and `proxyManaged: false`.
- A credential without `apiKey.name` or without `inject` rules.
- Different headers or formats within one credential, `scheme` and `username`.
- An `inject` domain with a port, `*` or `**`.
- `credentials` or `network` in the `runtime@1` config.

### What `credential@1` cannot say

`org.eclipse.enclave/credential-binding@1` adds to the credential with the same
`service`. A login token also uses the `apiKey` form, with `apiKey: false` in
its binding:

```yaml
  - type: com.docker.sandbox/credential@1
    optional: true
    config:
      service: example-login-token
      phase: runtime
      apiKey:
        name: EXAMPLE_LOGIN_TOKEN
        proxyManaged: true
        inject:
          - { domain: api.example.com, header: authorization, format: "Bearer %s" }
  - type: org.eclipse.enclave/credential-binding@1
    config:
      service: example-login-token
      env: [EXAMPLE_LOGIN_TOKEN, EXAMPLE_TOKEN]
      apiKey: false
```

| Field | Meaning |
|-------|---------|
| `service` | The `service` of a `credential@1` in the same spec. One binding per service |
| `env` | Env-var aliases, in order. Must contain `apiKey.name`, and replaces it as the list of variables |
| `file`, `priority`, `apiKey`, `placeholder` | As in [Credential sources](#credential-sources) |
| `requiredValuePrefix` | See [Required value prefix](#required-value-prefix) |
| `hostsFrom` | The `name` of a `host-variable@1`, see below |

`org.eclipse.enclave/host-variable@1` names variables that select a self-hosted
instance. The session gets their value unchanged, so it is not for secrets:

```yaml
  - type: org.eclipse.enclave/credential-binding@1
    config: { service: example-api-key, hostsFrom: example-host }
  - type: org.eclipse.enclave/host-variable@1
    config: { name: example-host, env: [EXAMPLE_HOST] }
```

How the value changes the hosts of the credential is in
[Self-hosted instances](#self-hosted-instances-hostsfromcredential). A
`host-variable@1` that no `hostsFrom` names is a load error, and so is a name
that is also a `service`.

Both capabilities are required: leave out `optional`. Other v3 runtimes refuse a
spec that uses them.

### From v1 to v3

| v1 | v3 |
|----|----|
| `credentials.sources.<id>` | `credential@1` with `service: <id>` |
| `env` with one variable | `apiKey.name` |
| `env` with several variables | `apiKey.name` is one of them, `env` of the binding lists all |
| `file`, `priority`, `apiKey`, `placeholder` | The same field of the binding |
| `network.serviceDomains`, `serviceAuth.<id>.hosts` | `apiKey.inject[].domain`, and `runtime.allow` of the network policy |
| `serviceAuth.<id>.headerName`, `valueFormat` | `apiKey.inject[].header`, `format` |
| `serviceAuth.<id>.requiredValuePrefix` | The same field of the binding |
| `serviceAuth.<id>.hostsFromCredential` and the source it names | `hostsFrom` of the binding and a `host-variable@1` |
| A source without a `serviceAuth` entry | None |

## Credentials in a v1 spec

`credentials.sources` declares the secrets, `network.serviceDomains` and
`network.serviceAuth` the hosts and headers. The service id is the same key in
each map. The Claude Code tool, written as one v1 spec:

```yaml
credentials:
  sources:
    anthropic-api-key: { env: [ANTHROPIC_API_KEY] }
    claude-code-oauth-token: { env: [CLAUDE_CODE_OAUTH_TOKEN], apiKey: false }

network:
  serviceDomains:
    api.anthropic.com: anthropic-api-key
    "*.anthropic.com": anthropic-api-key
  serviceAuth:
    anthropic-api-key: { headerName: x-api-key }
    claude-code-oauth-token: { headerName: authorization, valueFormat: "Bearer %s", hosts: [api.anthropic.com] }

providers:
  - name: anthropic
    credentials: [anthropic-api-key, claude-code-oauth-token]
    authFiles: [config.json, .credentials.json]
    securestorageDirEnv: CLAUDE_SECURESTORAGE_CONFIG_DIR
    authSession:
      mode: any
      checks:
        - { file: config.json, type: file_exists }
        - { file: .credentials.json, type: file_exists }
```

### Credential sources

| Field | Meaning |
|-------|---------|
| `env` | One or more env-var aliases for the same credential; an alias belongs to one source only. See [Env aliases](../auth.md#env-aliases) for how aliases resolve against each other. |
| `apiKey` | Enclave-native. Omitted or `true`: an API key. `false`: an OAuth or session token. |
| `file.path` | Optional host file to read the secret from; supports `~` |
| `file.parser` | Empty for the trimmed raw file content, or `json:<dot.path>` (for example `json:auth.token`) to extract a scalar from a JSON document |
| `priority` | `env-first` (default) reads the env aliases before the file; `file-first` the reverse |
| `placeholder` | Custom placeholder shape; see [Client-side credential format checks](#client-side-credential-format-checks) |

- The `json:` dot-path is split on `.`; it is not an RFC 6901 JSON Pointer. A
  malformed parser is a load error; a missing file or key silently falls back
  to the env aliases.
- `--no-api-key` suppresses only credentials whose `apiKey` is unset or `true`.

### Gateway header injection

| Field | Meaning |
|-------|---------|
| `serviceDomains.<host>` | Service id whose credential this host receives |
| `serviceAuth.<id>.headerName` | Header the credential goes into |
| `serviceAuth.<id>.valueFormat` | Go `fmt`-style format with `%s` (not `{secret}`). Empty: the raw value with no wrapping. Non-empty: must contain `%s`, for example `"Bearer %s"`. |
| `serviceAuth.<id>.hosts` | Enclave-native. Hosts declared on the service itself |
| `serviceAuth.<id>.requiredValuePrefix` | Limits gateway protection to one credential type; see [Required value prefix](#required-value-prefix) |
| `serviceAuth.<id>.hostsFromCredential` | Release to a self-hosted instance named by another credential; see [Self-hosted instances](#self-hosted-instances-hostsfromcredential) |

#### Pairing rules

The spec is rejected at load unless every service id in `serviceDomains` and
`serviceAuth`, and every `hostsFromCredential` reference, names a
`credentials.sources` id, and the pairing is complete both ways:

- Every service id in `serviceDomains` has a `serviceAuth` entry (otherwise
  the hosts would never reach the allowlist and the credential would be
  injected as a raw env value).
- Every `serviceAuth` entry has a host, from `serviceDomains` or its `hosts`.

Hosts that only need to be reachable belong in `network.allowedDomains`.

#### Several services on one host

`serviceDomains` maps a host to one service id; `serviceAuth.<id>.hosts`
lets several services share a host:

```yaml
network:
  serviceAuth:
    gitlab-token:        { headerName: private-token, hosts: [gitlab.com, "*.gitlab.com"] }
    gitlab-oauth-token:  { headerName: authorization, valueFormat: "Bearer %s", hosts: [gitlab.com, "*.gitlab.com"] }
    gitlab-job-token:    { headerName: job-token, hosts: [gitlab.com, "*.gitlab.com"] }
```

## Release rules

### Required value prefix

With `requiredValuePrefix`, startup fails while gateway protection is active
unless the real value starts with this literal (at most 256 bytes of
non-whitespace printable ASCII). It does not apply to unprotected env injection.
Codex uses `"at-"` to accept personal access tokens and reject Agent Identity
JWTs, whose client-side signature check cannot accept a placeholder.

### Self-hosted instances (`hostsFromCredential`)

For services that can point at a self-hosted instance. `hostsFromCredential`
names another `credentials.sources` id whose resolved value is a host. In a v3
spec, `hostsFrom` names a `host-variable@1`.

| Credential state | Release target | Allow set |
|------------------|----------------|-----------|
| Unset | The declared hosts | Unchanged |
| Set to a usable host | Only that host, matched exactly | The host is added, with the usual subdomain reach; declared hosts stay reachable |
| Set to an unusable value | Ignored, with a warning | Unchanged |

- The service still needs declared hosts.
- Replacing the declared hosts keeps an instance token away from the public
  host. Unlike declared hosts, the selected host does not cover subdomains:
  `gitlab.example.com`, not `runner.gitlab.example.com`.
- Values may be a host, `host:port`, or URL (scheme, port, and path are
  stripped); wildcards are rejected.
- The value is not persisted to the env store, so it lasts only for the run.

## Placeholders

With the gateway enabled, credentials with a `serviceAuth` entry, and every
`credential@1`, appear in the container as random placeholders (for the aliases
in [`environment.proxyManaged`](spec-reference.md#environment-environment)). The
MITM proxy substitutes the real value only in the declared header of HTTPS
requests to the declared hosts and denies inspected requests that break the
release rule. Other credentials of a v1 spec are plain env vars. A placeholder
generation error aborts startup instead of falling back to the real value.
User-facing behavior is in [Authentication](../auth.md#api-keys).

Only declare release hosts for credentials the client reads from the environment
without persisting them. A client that saves the placeholder to a file cannot
reuse it next session; file-backed and refreshable logins need separate
handling ([#133](https://github.com/eclipse-enclave/enclave/issues/133)). Auth
reconciliation warns about and skips contaminated files but does not intercept
client writes.

### Client-side credential format checks

Some clients reject the default placeholder shape,
`ENCLAVE_SECRET_<48 hex characters>`, before sending a request. Declare a
custom shape in the `credential-binding@1`, or in
`credentials.sources.<id>.placeholder` of a v1 spec:

```yaml
placeholder:
  prefix: "vendor_"
  suffix: "_end" # optional
  random: { encoding: hex, length: 48 }
```

`prefix` and `suffix` are optional literals, at most 256 bytes each, printable
ASCII without whitespace. `random.encoding` and `random.length` are required:

| Encoding | Random-body characters | Length range |
|----------|------------------------|--------------|
| `hex` | `0-9a-f` | 32–1024 |
| `base64url` | `A-Za-z0-9-_` (no padding) | 22–1024 |
| `alphanumeric` | `A-Za-z0-9` | 22–1024 |

- Length counts the random body only, sampled uniformly; the minimums give at
  least 128 bits of entropy. Static placeholders are not supported: values are
  fresh per session, shared across the credential's proxy-managed aliases, and
  never derived from the secret.
- The gateway replaces the whole value, with the usual HTTPS and release-host
  rules. In a v1 spec, a matching `serviceAuth` entry is required. The shape
  only applies while secret release is active, and it does not turn raw env
  injection into proxying.
- It covers syntactic client checks, not cryptographic validation, signing, or
  client-side transformations.
- Include `ENCLAVE_SECRET_` in the prefix or suffix when the client allows it,
  so the contamination guard also recognizes placeholders from earlier
  sessions; otherwise only the current session's values are checked.

## Providers

`providers[]` is Enclave-native and tool-only. It describes an auth provider,
as opposed to a raw credential.

| Field | Meaning |
|-------|---------|
| `name` | Provider name |
| `credentials` | List of service ids; an undeclared id is an error |
| `authFiles` | Auth files, relative to `sandbox.configDir`; copied by `enclave auth import` |
| `authSession` | Session detection: `mode` and `checks` |
| `oauthPorts` | OAuth loopback callback ports; see [OAuth callback ports](#oauth-callback-ports-oauthports) |
| `securestorageDirEnv` | Env var the tool reads to locate its credential-storage directory |

### Session detection (`authSession`)

Detection is per provider. By default a session exists if any of the
provider's auth files exists. For multi-provider auth files, set `mode` (`any`,
the default, or `all`) and `checks`. Each check has `file`, `type`, and, for
the JSON Pointer types, `pointer`:

| Check type | Passes when |
|------------|-------------|
| `file_exists` | The file exists |
| `json_pointer` | An RFC 6901 JSON Pointer resolves in a JSON file; `null` counts as present |
| `json_pointer_non_null` | The JSON Pointer resolves to a non-null value |

### OAuth callback ports (`oauthPorts`)

Each entry maps a loopback callback port, for example
`oauthPorts: [{ port: "1455" }]`. When the exact `-p <port>:<port>` mapping
exists, Enclave forwards it to the container's loopback interface.

| Field | Default | Meaning |
|-------|---------|---------|
| `port` | required | Callback port, as a string |
| `autoHintWhenNoSession` | `true` | Map the port automatically while the provider has no session. The mapping is skipped, with a message, while the port is in use on the host |
| `requireMappingWhenNoCredentials` | `true` | With no session and no env credential, fail startup unless the port is mapped exactly and free on the host. A skipped automatic mapping does not fail startup |

User-facing behavior per tool is in
[Authentication](../auth.md#oauth-callback-ports).

### Shared credential storage (`securestorageDirEnv`)

In the `shared` auth scope, Enclave points this env var at the shared auth
store mount, so the tool writes its credentials there. Claude uses
`CLAUDE_SECURESTORAGE_CONFIG_DIR` so concurrent sessions coordinate token
refresh ([Authentication](../auth.md#claude-and-concurrent-sessions)).

## Auth hooks (Go)

Tools with a `go/` directory can register auth hooks with
`auth.RegisterHooks()`. They run in a fixed order during runtime auth
preparation:

| Hook | Runs |
|------|------|
| `OnAuthReady` | After auth stores are prepared. Use `StorageHasSession` to gate behavior; it is true when any provider session is detected through `providers[].authSession` or auth file presence. |
| `AfterEnvInjected` | After API keys are injected as env vars |
| `FinalizeAuth` | Last chance to adjust config stores before the container starts |

After adding Go code, run `go generate ./cmd/enclave`; see
[Go code](README.md#go-code-tools-only).

## Checklist for authors

- The declared credentials and `providers[].credentials` cover every env-based
  auth input.
- OAuth and provider tokens are marked `apiKey: false` when `--no-api-key`
  should not suppress them.
- `enclave auth import --tool <tool>` copies the required auth files
  (`providers[].authFiles`).
