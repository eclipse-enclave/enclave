# Security boundaries

What Enclave protects against, where its boundaries are, and the risks that
remain. Enclave reduces an agent's access to the host and the network; it is
not a hardened container-escape boundary.

| Engine | Status |
|--------|--------|
| Rootful Docker | Default; apply [host hardening](host-hardening.md) where the workflow allows |
| Rootless Podman | Supported with `--backend podman` ([rootless engines](rootless.md)) |
| Rootless Docker | Not supported ([why](rootless.md)) |
| QEMU | Experimental, no restricted egress ([below](#network-boundary)) |

## Host filesystem

- Enclave refuses to run as root: the agent would run as UID 0, which is host
  root on bind mounts under rootful Docker, and its files would become
  root-owned. Only `--allow-root` or `ENCLAVE_ALLOW_ROOT=1` overrides this, not
  config. [userns-remap](host-hardening.md#enable-userns-remap) limits what
  container UID 0 maps to.
- The project is a writable host bind mount by default, so agent changes are
  real host changes. `--project-mount readonly` makes it read-only and clamps
  writable additional mounts inside it.
- `--worktree-metadata readonly|none` protects or omits linked-worktree gitdir
  and commondir mounts; read-only metadata makes Git writes such as `git add`
  fail.
- Additional directories are mounted only from explicit CLI or config inputs.
  Home and its parents, hidden home entries, per-user application data,
  Enclave's own roots, and the SSH agent socket are refused, read-only or not.
  Per-path exceptions warn on every start, but cannot unlock home, Enclave's
  roots (which would let the agent widen its own policy or add host commands),
  or the agent socket; only `--allow-sensitive-mounts` or
  `ENCLAVE_ALLOW_SENSITIVE_MOUNTS=1` can, never config. Devcontainer and
  `.git`-pointer mounts stay blocked. Rules:
  [Sensitive mounts](../mounts.md#sensitive-mounts).
- Per-project Enclave config lives outside the worktree, keyed by project
  hash, so neither the repository nor a session can write it. It may set any
  option except the [global-only](../configuration.md#global-only) ones, so it
  cannot change binary updates or re-enable a command the user disabled.
- Existing Git config files and hooks directories are read-only, also for
  submodules, but the rest of the Git metadata is writable: an agent can
  still redirect Git to an unprotected config, affecting later Git commands
  on the host. Use `--project-mount readonly` when metadata must not change,
  and `--worktree-metadata readonly` for linked worktrees; see
  [Git](../git.md).

## Host images

The [image inbox](../image-inbox.md) hands host images to an agent under
these rules:

- Nothing display-shaped enters the container: no X11 or Wayland socket, no
  session D-Bus, no portal, no clipboard. Sessions without `--image-inbox`
  get no inbox mount at all.
- Only an explicit `enclave img import` adds a host image. There is no
  clipboard watching, and the container has no channel to trigger an
  import.
- The inbox is mounted read-only, so the agent cannot write, delete, or
  request host images.
- Content is validated on the host: PNG or JPEG only, content-sniffed
  against the type the clipboard or file extension advertises, at most
  10 MiB, written with mode 0600 into a 0700 directory.
- Inboxes are per project, and `img import` refuses to guess a target, so an
  agent never sees another project's host images.
- Native paste adds no access. The `xclip` and `wl-paste` in the container
  are Enclave shims that read only the read-only inbox, and only its newest
  host image shortly after import; see
  [Native paste shims](../image-inbox.md#native-paste-shims). The container
  still has no clipboard.

Residual risks:

- Metadata such as EXIF, including GPS coordinates from a phone photo, is not
  stripped. Strip it before importing when that matters.
- Every inbox-enabled session of the project reads every host image imported
  for the project while the inbox exists, not only the one whose path you
  pasted.
- A screenshot shows the agent whatever was on screen, including secrets in
  other windows.

## Project-controlled execution

Treat an untrusted repository as executable input and review its devcontainer
and environment files first:

- The project `.env` is loaded into the container environment, except the
  reserved `PROJECT_DIR`, `HOST_PROJECT_DIR`, `TOOL`, and `ENCLAVE_*` keys,
  which are ignored with a warning naming the key and its source. Devcontainer
  `containerEnv` and `runArgs` environment values follow the same rule.
- A devcontainer `runArgs` `--env` or `-e` entry has to carry its value
  (`KEY=VALUE`). A bare name or pattern is ignored with a warning, so the
  repository cannot select host environment variables this way.
- The project `.env` has to resolve to a regular file inside the project
  directory. A symlink with a relative target inside the project is followed.
  A `.env` that resolves outside the project, through an absolute symlink, or
  to a directory or a special file is ignored with a warning.
- The project `.env` and the devcontainer `containerEnv` and `runArgs`
  environment values (`--env`, `-e`, `--env-file`) are repository content, so
  Enclave does not take the proxy variables (`HTTP_PROXY`, `HTTPS_PROXY`,
  `FTP_PROXY`, `ALL_PROXY`, `NO_PROXY`) or the TLS trust variables
  (`SSL_CERT_FILE`, `SSL_CERT_DIR`, `REQUESTS_CA_BUNDLE`, `CURL_CA_BUNDLE`,
  `NODE_EXTRA_CA_CERTS`, `GIT_SSL_CAINFO`) from them, in upper or lower case,
  with or without the gateway; each is ignored with a warning naming the key.
  Set them in the host environment and pass them with `--pass-env`.
  Tool settings, including a tool's own project configuration, can still
  choose their own proxy and certificates.
- A devcontainer `runArgs` `--env-file` has to resolve to a regular file
  inside the project directory, as the project `.env` does. See
  [run arguments](../tools.md#devcontainer-support).
- Devcontainer mode reads the project's `devcontainer.json`; filtered mounts,
  [run arguments](../tools.md#devcontainer-support), and lifecycle commands
  still shape the container. Its Dockerfile, ignore files, and build context
  must lie inside the project; the Dockerfile's `RUN` steps execute during the
  image build.
- `commands.initFiles` and `files/workspace` of enabled extensions may write
  into the project under their documented overwrite rules.

## Network boundary

Restricted sessions use a gateway sidecar (dnsmasq, iptables and ipset, an
HTTP/TLS proxy) that enforces the domain allowlist by DNS and Host/SNI; see the
[network request flow](../runtime/network-request-flow.md). Limits:

- An allowed IP is reachable on any port; ports other than 80 and 443 skip the
  proxy and the log. Broad CDN allowlists widen the tunneling surface.
- The gateway is privileged (`NET_ADMIN`, `NET_RAW`) and shares the tool's
  network namespace, so a gateway vulnerability can weaken policy.
- The allowlist is destination policy, not content policy: paths, methods,
  bodies, responses, and a service's own proxy or relay features are not
  constrained. Treat every allowlisted service as part of the trust boundary.
- The network log records decisions, not all traffic: in `coarse` mode a reused
  TLS connection is one event, successful DNS lookups are not logged, and
  request detail exists only for plaintext HTTP and MITM'd hosts
  (`--network-log=requests` or `full` closes the HTTPS gap). A missing event proves
  nothing; see [Coverage and granularity](../networking.md#coverage-and-granularity).
- In unrestricted mode only TCP 80 and 443 are logged at all; see
  [Unrestricted mode](../networking.md#unrestricted-mode).
- The experimental QEMU backend runs unrestricted, without a gateway (so
  without a network log) and without gateway-side credential release.

Restricted gateways drop inbound IPv4 and IPv6 by default, admitting only
loopback, established or related replies, and published ports (including
OAuth callbacks). Unrestricted sessions have no inbound filter, with or without
a gateway.

Unrestricted sessions start a gateway too, but it only observes: it redirects
TCP 80 and 443 through the proxy to write the network log and enforces nothing.
It still runs privileged, so a gateway vulnerability is in scope for
unrestricted sessions as well. `--disable-gateway` runs an unrestricted session
without it.

Each Docker and Podman session has its own bridge network (the gateway attaches
when one runs, the tool with `--disable-gateway`), so other networks and
sessions cannot route to its listeners:

| Engine | Bridge isolation |
|--------|------------------|
| Docker | Always isolated |
| Podman with netavark | `isolate=strict` |
| Older netavark, or a Podman CLI rejecting `strict` | `isolate=true` with a warning; non-isolated Podman networks can still route in |
| netavark's native `firewalld` driver | [None](https://github.com/containers/netavark/blob/main/docs/netavark-firewalld.7.md) |

The gateway's inbound filter still protects restricted sessions in the weaker
cases. Published ports keep the reach of their host binding: Docker Desktop's
`host.docker.internal` can let another container reach a port published on
host loopback. Enclave adds no authentication to services published with `-p`,
so privileged services need their own.

> [!WARNING]
> Isolation and loopback publishing rely on engine-managed firewall rules
> (Docker's on the host, netavark's in Podman's rootless namespace). A Docker
> daemon with `"iptables": false` or `"ip6tables": false` and no equivalent
> rules is unsupported;
> [disabling Docker's firewall integration can expose bridge-container ports](https://docs.docker.com/engine/network/packet-filtering-firewalls/#prevent-docker-from-manipulating-firewall-rules).
> Enclave shows the relevant `docker info` warnings; see
> [host hardening](host-hardening.md).

`--network-log=full` stores request and response headers, bodies, and
WebSocket messages on the host. Captures replace known released values with
placeholders, but prompts, file contents, and credentials without a release
rule are stored as sent. See [Full capture](../networking.md#full-capture).

## Secrets

- Host environment variables pass only when an extension declares them or
  `--pass-env` selects them. Devcontainer `${localEnv:NAME}` expands only a
  short list of non-secret session variables; see
  [devcontainer support](../tools.md#devcontainer-support).
- Credentials with an HTTP release rule appear as placeholders; the gateway
  releases the real value only in the configured header to matching HTTPS
  hosts ([API keys](../auth.md#api-keys)). Credential files and secrets without
  a release rule can hold real values in the config or auth store.
- A configured SSH key is available to every session of every project and
  tool, and SSH on port 22 bypasses the proxy, so pushes never appear in
  `network.log`. See [SSH keys](../auth.md#ssh-keys).
