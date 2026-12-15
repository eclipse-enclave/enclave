# Networking

How Enclave restricts outbound network access, how to allow more domains,
forward ports in both directions, and read the network audit log.

## How it works

Two settings shape a session's network:

- The network mode is the egress policy: `restricted` (the default) allows
  only allowlisted domains, `unrestricted` allows everything.
- The gateway is the sidecar container (dnsmasq and a transparent proxy) whose
  network namespace the session shares. It writes the network log in both
  modes and enforces the policy in restricted mode.

In restricted mode, DNS resolves only allowlisted domains, and the proxy checks
the HTTP `Host` header or TLS SNI against the same allowlist. Pass and deny
decisions are logged to
`~/.local/state/enclave/projects/<project-hash>/<tool>/logs/network.log`
([reading the log](#reading-the-network-log)). See
[Network request flow](runtime/network-request-flow.md) for the request path
and [Security boundaries](security/README.md#network-boundary) for the limits.

| Mode | Selected by | Effect |
|------|-------------|--------|
| Restricted | Default | Gateway enforces the allowlist |
| Unrestricted | `--allow-all-network`, `allow_all_network` config key, or `enclave network set-mode unrestricted --global` | All outbound traffic allowed; the gateway only logs ([Unrestricted mode](#unrestricted-mode)) |

## Unrestricted mode

```bash
enclave --allow-all-network
```

An unrestricted session still starts a gateway, which only observes. It
installs no inbound or outbound filters, leaves IPv6 and Docker's DNS resolver
untouched, and connects each redirected connection to the address the client
dialled, so `/etc/hosts` entries, split DNS, and IP-pinned endpoints behave as
without a gateway. It adds no headers to the requests or responses it parses,
sets no response-header timeout, and passes responses to the client with their
original encoding. Declared secrets are injected with their real values; the
gateway releases none.

TCP ports 80 and 443 go through the proxy and are logged as in restricted
mode, with the rule `unrestricted`:

- Plaintext HTTP gets an `http` event per request; HTTPS gets a `tcp` event per
  connection, or an `http` event per request with `--network-log=requests`.
  `--network-log=full` logs like `requests` here and warns that no captures
  are stored; full capture requires restricted networking.
- TLS without SNI and non-HTTP traffic on these ports, meaning anything that
  does not open with an HTTP/1 request line, are passed through and logged as
  a `tcp` event without a domain; so is a first line longer than 8 KiB.
- Requests for an explicit proxy on port 80, such as the `CONNECT` sent for
  `HTTPS_PROXY=http://proxy:80` or an absolute-form `GET http://host/`, reach
  that proxy unchanged and are logged as a `tcp` event for the requested host.
- A connection made straight to the gateway's proxy ports has no destination:
  an HTTP request to 15080, or to an intercepted host on 15443, gets `400` with
  the rule `invalid-host`; other TLS on 15443 is passed through to its SNI host
  on port 443; anything else is closed and logged with the rule
  `upstream-error`.
- Everything else passes unlogged: other TCP ports (SSH included), UDP
  (including QUIC/HTTP3 and DNS), and IPv6 web traffic when the gateway cannot
  set up IPv6 NAT. There are no `dns` events, since the gateway does not
  resolve names. A quiet unrestricted log is not a quiet session.

Costs:

- The gateway image is built on first use, and every session start waits for
  the gateway.
- If the gateway cannot start, the session does not start; the error suggests
  `--disable-gateway`. With `--no-rebuild` and no gateway image, the session
  fails the same way.
- If the proxy inside the gateway dies, the gateway removes its redirects and
  traffic flows unlogged. If the gateway container stops, the session loses
  network access, because it shares the gateway's network namespace.
- The gateway's proxy listens on loopback ports 15080 and 15443 in the
  namespace the session shares, so a server inside the session cannot use those
  ports, and the session refuses to start if `-p` publishes one of them as a
  container port. Use another container port, or `--disable-gateway`.
  Restricted sessions have the same limit. The proxy listens only on loopback,
  so publishing another container port never reaches it.

To run without a gateway, and without a network log:

```bash
enclave --allow-all-network --disable-gateway   # Config key: "disable_gateway": true
```

This is the unrestricted session of earlier releases: the tool container is
attached to the session network directly. `--disable-gateway` requires
unrestricted mode and never implies it; in restricted mode the run fails.

The experimental `qemu` backend has no restricted egress and no gateway, so it
always runs unrestricted: selecting it implies `--allow-all-network` and
`--disable-gateway` with a notice, and `--allow-domain` is rejected.

## Adding custom domains

| Scope | How |
|-------|-----|
| One run | `--allow-domain <domain>` (repeatable or comma-separated) |
| All projects | `allow_domains` in `~/.config/enclave/config.json`, or `enclave network add-domain <domain> --global` (writes `~/.config/enclave/network.jsonc`) |
| One project | `allow_domains` in `~/.config/enclave/projects/<hash>/config.json` |

```bash
enclave --allow-domain api.deepseek.com,api.example.com
```

- `--allow-domain` changes only the running gateway's policy, not policy or
  project files. It replaces `allow_domains` for the run; `+api.example.com`
  adds to the configured list and `-api.example.com` drops one.
- Only bare DNS names are accepted, without schemes, paths, ports, or
  wildcards.
- A domain blocked by a deny rule stays blocked; session start reports it
  separately.
- It has no effect with `--allow-all-network`: unrestricted mode has no
  allowlist to extend, whether or not a gateway runs.

A project policy at `~/.config/enclave/projects/<hash>/network.jsonc` can set
`"inherit_global_policy": false` to ignore the domain entries of
`domains.global` and `domains.tools` in the global policy. The project's own
entries still apply; mode, resolver, built-in tool allowlist, and
extension-domain precedence are unchanged.

## Upstream resolver

The gateway forwards allowlisted lookups to one upstream resolver, `8.8.8.8` by
default. Set `advanced.resolvers` in `~/.config/enclave/network.jsonc` to
replace it; only the first IPv4 entry is used, and a global entry takes
precedence over a project one:

```jsonc
{ "advanced": { "resolvers": ["1.1.1.1"] } }
```

`127.0.0.11` selects Docker's embedded DNS, which forwards to the resolver the
Docker daemon uses. That keeps internal or VPN names resolvable, but makes the
session's DNS depend on the daemon's configuration. Apply the change to
running sessions with `enclave network apply`, or restart them.

## Overriding the main allowlist

These files replace the built-in allowlist without rebuilding the image; the
project file takes precedence:

- Global: `~/.config/enclave/gateway-allowlists/<tool>.conf`
- Project: `~/.config/enclave/projects/<project-hash>/gateway-allowlists/<tool>.conf`

Use dnsmasq `server=` or `conf-file=` lines that reference
`/etc/dnsmasq.allowlists/...`. Without an override, the tool's own
`gateway-allowlist.conf` applies, read from
`~/.config/enclave/extensions/tools/<tool>/` before the built-in extension tree
(so a user-installed tool enforces the allowlist it ships). A tool without one
falls back to the broader `base.conf`. The built-in allowlists live in
`runtime-assets/gateway-allowlists/` and are baked into the image.

## Managing the network policy

```bash
enclave network status                              # Policy status and sync state of running gateways
enclave network print                               # Effective dnsmasq config
enclave network diff                                # Changes from built-in defaults
enclave network add-domain example.com --global     # Allow a domain
enclave network remove-domain example.com --global  # Remove a domain
enclave network set-mode unrestricted --global      # Or: restricted
enclave network apply                               # Apply policy to running gateways
```

`status`, `print`, and `diff` show the policy a run with the same options would
enforce: tool allowlist and spec domains, features' allowed and denied domains,
credential release hosts, [request filter hosts](#request-filter-hosts),
`allow_domains`, and `allow_all_network`. They accept
the run flags that shape it ([CLI reference](cli-reference.md#network)), for
example `enclave network print --features +github-cli --allow-domain api.example.com`.
`print --json` emits a versioned envelope; see
[`network print --json`](integration.md#network-print---json).

- Configured options such as `devcontainer` or `backend: qemu` are honored.
  `print` and `diff` take no `--backend`; preview `run --backend qemu` with
  `--allow-all-network`.
- Not shown: sessions started with `enclave devcontainer run|shell` (no flag
  selects devcontainer mode, and it drops the default features), and hosts
  chosen at start through `serviceAuth.hostsFromCredential`.
- In unrestricted mode, `print` emits only `# Mode: unrestricted`.
- Invalid options make `print` and `diff` fail (`print` also rejects an unknown
  tool); `status` warns and summarizes the tool spec and policy files.
- `apply` and the running-gateway comparison in `status` use the tool spec and
  policy files only, not the options a session recorded.

Changes are global only; `--project` scope is planned. `add-domain`,
`remove-domain`, and `set-mode` apply the result to running gateways of the
current project, for every tool (so they take no `--tool`). `--no-apply` only
persists; `--all-running` targets every running gateway on the host.
`enclave network apply` (optionally `--tool` or `--all-running`) pushes the
persisted policy on demand.

A running gateway keeps the network mode its session started with, so
`set-mode` reaches a running session only after a restart, in both directions.
`apply` reports gateways of unrestricted sessions as `SKIPPED` and never writes
a policy into them; `status` shows them as `UNRESTRICTED` instead of in sync or
stale.

## Request filter hosts

A [request filter](filters.md) selected with `--filters` or the `filters` key
adds the hosts it governs to the session allowlist
([Hosts](extensions/filter-spec.md#hosts)). The gateway terminates TLS for
all governed names whatever `network_log` says and evaluates every request
against the filter, so each request is an `http` event.

- The firewall puts the addresses governed names resolve to into a second
  ipset that only the proxy may reach, on TCP 80 and 443. The session's web
  traffic gets there through the proxy. Everything else to those addresses,
  such as HTTP/3 over UDP 443 or another port, is rejected, also when an
  allowlisted host that no filter governs shares the address. IPv6 egress is
  closed in restricted mode anyway.
- Deny rules block governed names like any other name: a feature that denies
  `googleapis.com` blocks a filter's `gmail.googleapis.com`. Session start
  warns about each host the active preset uses that a deny rule covers, with
  the capabilities that will fail.
- A filter's [confined domains](extensions/filter-spec.md#confine) are
  blackholed, apart from the names a filter governs. With the gws filter,
  which confines `googleapis.com`, `gmail.googleapis.com` resolves and
  `storage.googleapis.com` does not, also when a tool allowlist lists
  `googleapis.com`. The proxy checks the same.
- `status`, `print`, and `diff` take `--filters` and list each filter's hosts
  and confined domains. `print --json` reports them in
  [`filters`](integration.md#network-print---json).
- `apply`, and `add-domain`, `remove-domain`, or `set-mode` applied to running
  gateways, keep the hosts each gateway's filters govern and the domains they
  confine. The gateway records both when it starts, so later filter updates
  do not change them.
- `set-mode unrestricted` fails without saving while a session in its scope
  runs filters, since filters need restricted mode. With `--no-apply` it only
  changes the mode of new sessions, which then cannot select filters.

## Port direction: `-p` vs `--bridge-port`

| Flag | Direction | Example |
|------|-----------|---------|
| `-p <port>` | Container to host | Open the agent's dev server on port 3000 from the host browser |
| `--bridge-port <port>` | Host to container | Let the agent reach a host MCP server at `localhost:9800` |

`-p` takes Docker's publish forms: `3000`, `8080:80` (host:container),
`127.0.0.1:8080:80` (host IP), and a host port of `0` (`0:3000`,
`127.0.0.1:0:3000`) to let the engine pick a free port, which avoids
collisions between sessions. The assigned port is printed at start and listed
under `ports` in `enclave ps --json`. Auto-assigned ports work with Docker and
Podman; the `qemu` backend rejects port `0`. Without a host IP, ports bind
`127.0.0.1`. Container ports 15080 and 15443 are taken by the gateway proxy in
every session with a gateway, and publishing them is an error; see
[Unrestricted mode](#unrestricted-mode).

## Bridging host ports

```bash
enclave --bridge-port 9800,9801    # Or repeat the flag; config key: "bridge_ports": ["9800"]
```

Sessions with a gateway, restricted or unrestricted, use DNAT in the gateway,
with a userspace proxy as fallback; sessions started with `--disable-gateway`
run the proxy in the tool container. The
automatic IDE bridge works the same way, discovers VS Code extension ports from
`~/.claude/ide/*.lock`, and is merged and deduplicated with explicit ports.

### Linux: host service configuration

With Docker Engine on Linux, `host-gateway` resolves to the default bridge's
gateway (typically `172.17.0.1`), while traffic comes from the session's own
bridge and subnet. The host service must bind to that gateway address, not
`127.0.0.1`, and the firewall must allow the session subnet on the session
bridge. Docker Desktop reaches host loopback through its VM, so this does not
apply there.

Capture the values while the session runs:

```bash
SESSION_NAME=enclave-codex-abc123abc123-main
SESSION_NETWORK=$(enclave ps --json | jq -r --arg name "$SESSION_NAME" '.[] | select(.name == $name) | .network.name')
SESSION_SUBNET=$(enclave ps --json | jq -r --arg name "$SESSION_NAME" '.[] | select(.name == $name) | .network.subnet')
NETWORK_ID=$(docker network inspect "$SESSION_NETWORK" --format '{{.Id}}')
SESSION_INTERFACE="br-${NETWORK_ID:0:12}"
HOST_GATEWAY=$(docker network inspect bridge --format '{{(index .IPAM.Config 0).Gateway}}')
```

Bind the service to `$HOST_GATEWAY`, not `0.0.0.0`, which also exposes it
externally, and allow only that source and destination (UFW shown):

```bash
my-mcp-server --host "$HOST_GATEWAY" --port 9800

sudo ufw allow in on "$SESSION_INTERFACE" from "$SESSION_SUBNET" to "$HOST_GATEWAY" port 9800 proto tcp

# Remove the rule when the bridge is no longer needed.
sudo ufw delete allow in on "$SESSION_INTERFACE" from "$SESSION_SUBNET" to "$HOST_GATEWAY" port 9800 proto tcp
```

The interface and subnet change every session, so recreate the rule after each
start. A stable rule needs a known Docker `default-address-pools` range and an
iptables or nftables match on the `br-` prefix and that range; it also admits
other Docker bridges from the range, so prefer the per-session rule when those
containers are less trusted. Other firewalls need the equivalent: the session
subnet on the session bridge, to the default-bridge gateway and port only. In
the session, the service stays at `localhost:9800`.

## Reading the network log

```bash
enclave network log                        # Current project and tool
enclave network log --follow               # Stream new events
enclave network log --summary              # Per-domain aggregate
enclave network log --verdict deny         # Only what was blocked
enclave network log --domain '*.github.com' --since 10m
enclave network log --json | jq            # The integration contract
enclave network log --show-capture <id>    # One exchange recorded by --network-log=full
```

The log is read from disk, so exited sessions remain visible. All flags are in
the [CLI reference](cli-reference.md#network).

- `--session <container>` reads one session. It uses Docker when reachable, so
  another project's session can be named; otherwise it reads this project's
  log. A name on no event is an error. Concurrent sessions of a project and tool
  share one file, so it filters on the `session` field; events from before
  session stamping have none and are not shown.
- `--all-running` merges every running gateway's log by timestamp and needs
  Docker.
- `--since` takes a duration (`10m`), an RFC3339 time, or `session`: the start
  of the most recent session in scope, which must cover exactly one session.
  It then shows only that session's events, even if a concurrent session
  shares the file; with `--session` it is that session's start.

Output is aligned text. `--json` alone emits the raw JSONL events; with
`--summary` it emits one JSON object. Events without a host name (such as a TLS
connection denied at the ClientHello) are grouped as `(no domain)`, an empty
`domain` in JSON, so summary totals match `--verdict deny`. Policy denials
(`allowlist` on `http`/`tcp`, `nxdomain` on `dns`) show `blocked by policy` in
the rule column; JSON keeps the raw rule. Color follows `NO_COLOR` and
`ENCLAVE_COLOR` and is off when stdout is not a terminal.

### What is recorded

| Type | Written by | Notes |
|------|-----------|-------|
| `http` | MITM proxy | One per request: method, path (never the query string), status, byte counts. Every plaintext HTTP request; HTTPS only where the proxy terminates TLS. In `full` mode, `capture_id` names its [capture](#full-capture) |
| `tcp` | MITM proxy | One per TLS connection at the ClientHello: SNI host, verdict, matched rule. Requests inside are not visible |
| `dns` | DNS audit translator | One per denied or failed lookup. `rule`: `nxdomain` (blocked by policy), or `upstream-servfail`, `upstream-refused`, `upstream-nxdomain` |
| `session` | Host, at gateway start | Boundary marker. Not an audit event: excluded from `--summary`, never matched by `--verdict`, `--domain`, or `--type` |

Requests to a host a request filter governs carry rule `filter` and the
fields `filter`, `op` (the matched operation), `capability`, and on denials
`reason` ([Deny reasons](filters.md#deny-reasons)). The rule is
`secret-injection` instead for a release placeholder and `upstream-error` when
the upstream fails. The text view shows `<filter>:<op>` and the reason in the
rule column. A request the gateway inspects that carries a filter's
placeholder in a header or the URL to another host is denied with rule
`filter` and reason `placeholder`
([Placeholder scope](security/request-filters.md#placeholder-scope)).

A blocked lookup usually logs two `dns` events (A and AAAA). `NODATA` answers
are not recorded, because dnsmasq returns `NODATA-IPv6` for every allowlisted
host without an IPv6 record.

### Coverage and granularity

The log records decisions and connections, not traffic volume, so a quiet log
does not mean a quiet session:

- Successful DNS lookups are never recorded, and dnsmasq answers repeats from
  its cache.
- In `coarse` mode (default), an HTTPS connection is one `tcp` event; the rest
  is tunneled undecrypted. A long-lived HTTP/2 connection, such as an agent's
  model API connection, logs once for hundreds of requests, while short-lived
  connections (`git fetch`, CLI calls, reconnecting pollers) log each time and
  dominate the log.
- `http` events for HTTPS need TLS termination. In `coarse` mode that happens
  only for hosts of a declared credential's HTTP release rule, when the
  credential was resolved, and for names a request filter governs. A tool
  logged in with OAuth instead of an API key therefore gets no request-level
  events for its API host.
- An upgraded connection (WebSocket, SPDY for `kubectl exec`) is one `http`
  event with status `101`, logged when it closes or the proxy stops. Its
  traffic gets no separate events, even with `--network-log=requests`; `full`
  stores WebSocket messages in its capture.
- Only ports 80 and 443 go through the proxy. Other ports, such as SSH on 22,
  reach allowlisted IPs directly and are never recorded.
- Unrestricted sessions have further gaps; see
  [Unrestricted mode](#unrestricted-mode).

The audit log keeps a 16 KiB prefix of unusually long methods, domains, paths,
and content types, followed by `...[truncated]`. Forwarded requests and
full-capture URLs are unchanged.

### Request-level logging

`enclave --network-log=requests` routes all allowlisted HTTPS through the
gateway's MITM proxy, giving one `http` event per request. Clients that pin
certificates or use custom trust stores may fail. The container trusts the
gateway CA through `SSL_CERT_FILE`, `REQUESTS_CA_BUNDLE`, and `GIT_SSL_CAINFO`
(`/tmp/enclave-ca/ca-certificates.crt`: system bundle plus gateway CA, written
at startup) and `NODE_EXTRA_CA_CERTS`. They are set on the container, so
`docker exec` processes such as an attached IDE backend trust it too. Only the
CA persists on the host; leaf certificates stay in each gateway container.
Git needs its own variable because its TLS library ignores `SSL_CERT_FILE`.

`--network-log=full` does the same and, in restricted mode, also stores headers,
bodies, and WebSocket messages; see [Full capture](#full-capture).

### Rotation

At session start, a log over 32 MB is copied to `network.log.1` (replacing the
old copy) and truncated in place; the reader reads `.1` first. Truncating keeps
the file a running gateway has bind-mounted. A session never rotates its own
log, so one long session can exceed the cap, and worst-case use is about twice
the cap per project and tool. Concurrent starts serialize on
`network.log.lock`, so neither discards the other's copy.

## Full capture

`--network-log=full` (`"network_log": "full"`) keeps everything `requests` mode
does and also stores the request line, headers and body of every request the
MITM proxy relays, together with the response status, headers and body, and
the messages of WebSocket connections. It is off unless selected, and meant for
debugging a tool's API traffic or checking what an agent sent out. While it
captures, the proxy asks upstreams for uncompressed responses and offers no
WebSocket compression, so captured traffic uses more bandwidth.

```bash
enclave --network-log=full
enclave network log --type http --since session   # rows end in "capture <id>"
enclave network log --show-capture 3f9a0c1d2e4b5a69
```

**A capture is sensitive.** Request bodies are stored as the agent sent them,
including prompts, file contents, and any token the agent read and put into a
request. Query strings and cookies are stored too, and so are credentials an
upstream issues: a session or access token in a response body, and the header
that later sends it back, are stored as they crossed the proxy and stay valid
until they expire. Treat the capture directory like the credentials it
contains.

### Secrets in captures

The proxy snapshots each request before it releases secrets into the headers or
a request filter injects its token, so the capture holds the placeholders the
sandbox sent, never the real values. A released value that shows up anywhere
else, such as an upstream echoing the credential in a response header or body,
is replaced by its placeholder before it is written. The replacement matches the
value's literal bytes, so a response body has to arrive unencoded: the proxy
asks for that, and when an upstream compresses a response anyway, the capture
keeps its headers but not its body (`bodyOmitted`), and the client receives it
unchanged. The replacement also misses a value that is URL-encoded, escaped in
JSON, or in base64. A request body the client compressed is forwarded unchanged
but not stored either. Credentials without an HTTP release rule are ordinary
request content and are stored as sent.

### Capture store

Captures live next to the network log, one directory per session:

```text
~/.local/state/enclave/projects/<project-hash>/<tool>/logs/capture/<session>/
  <id>.json             request line, headers, response head, body metadata
  <id>.request.body     request body as sent upstream
  <id>.response.body    response body as relayed to the client
  <id>.messages.jsonl   WebSocket messages, one JSON object per line
  <id>.open.json        record of a WebSocket that is still open
```

The `http` event of a captured request carries the ID in `capture_id`, so its
record is `capture/<session>/<capture_id>.json` with `<session>` from the
event's `session` field. Requests the gateway denies were not relayed and have
no capture. The record and the event are written when the exchange ends, so a
stream that is still open has neither yet. A WebSocket is visible earlier:
once its handshake is relayed, `<id>.open.json` holds the record so far and
`<id>.messages.jsonl` grows as messages cross, so `tail -f` follows the
conversation; list `*.open.json` to find the IDs of open WebSockets. When the
connection closes, `<id>.json` replaces the open record and the `http` event is
logged. When the proxy stops, for example because `enclave network apply`
restarts it, it closes its WebSockets first so that they are recorded; the
files of one cut off by a crash are removed when a session of the same name
starts. The `capture` directory is private to your user. The session
directories below it are world-writable, because the gateway's proxy runs as a
different UID, and rely on that parent for protection. The capture files
belong to that UID: under rootful Docker `ls -l` shows whichever host account
has the same UID (for example `messagebus`), and under rootless Podman a
subordinate UID. You can read and delete them, but not modify them.

The record (`schemaVersion: "1"`, `kind: "network-capture"`) looks like this:

```json
{
  "schemaVersion": "1",
  "kind": "network-capture",
  "id": "3f9a0c1d2e4b5a69",
  "session": "enclave-claude-e9671acd2448-1",
  "ts": "2026-10-21T10:11:12.345678Z",
  "durationMs": 1830,
  "request": {
    "method": "POST",
    "url": "https://api.anthropic.com/v1/messages?beta=true",
    "proto": "HTTP/1.1",
    "headers": {"Content-Type": ["application/json"], "X-Api-Key": ["<placeholder>"]},
    "body": {"file": "3f9a0c1d2e4b5a69.request.body", "bytes": 48213, "storedBytes": 48213}
  },
  "response": {
    "status": 200,
    "proto": "HTTP/1.1",
    "headers": {"Content-Type": ["text/event-stream"]},
    "body": {"file": "3f9a0c1d2e4b5a69.response.body", "bytes": 10422, "storedBytes": 10422}
  }
}
```

- Request headers are those the client sent, before secret release and before
  the proxy adds `X-Forwarded-For` and `X-Forwarded-Proto`. Response headers are
  those relayed to the client.
- `body` is absent when a message had none. `bytes` counts what crossed the
  proxy and `storedBytes` what the file holds. `truncated: true` marks a body
  that is not stored whole: cut at the size cap or the session budget,
  interrupted, or a request body the upstream
  answered before reading to the end, in which case what the client sent
  afterwards is not recorded. `file` is relative to the record and absent when
  nothing was stored.
- Stored bodies have known secret values replaced. A request or response
  whose `Content-Encoding` is anything but `identity` has no `body`, and its
  `bodyOmitted` is `unexpected content encoding`.
- When the request could not be relayed, `error` says why and `response` may be
  absent.
- A WebSocket has a `websocket` object, described below. Other upgraded
  connections (status `101`) record the handshake only.
- Fields are only added, never renamed or removed.

#### WebSocket messages

The record of a connection upgraded to WebSocket describes its messages file:

```json
"websocket": {
  "file": "3f9a0c1d2e4b5a69.messages.jsonl",
  "messages": 42,
  "storedMessages": 42,
  "bytes": 498380,
  "storedBytes": 498112
}
```

- `messages` counts the messages both sides sent and `storedMessages` those in
  `file`. `bytes` counts what crossed the proxy after the handshake, and
  `storedBytes` is the size of `file`. `truncated: true` marks a WebSocket not
  stored whole. `error` says why the frames of one side could no longer be
  followed; its later messages are not captured. A frame with a reserved bit
  set, which only an extension the proxy did not offer could set, is such a
  case.
- The proxy offers upstreams no WebSocket extension. When a handshake response
  accepts one anyway, such as `permessage-deflate`, the messages are relayed
  unchanged but not stored. The handshake remains visible while open, with
  `messagesOmitted: "unexpected WebSocket extension"` and no messages file;
  its counters stay zero.
- In `<id>.open.json`, `open` is `true` and the counts are not filled in yet.

Each line of the messages file is one message:

```json
{"ts":"2026-10-21T10:11:13.204518Z","from":"client","type":"text","bytes":2304,"storedBytes":2304,"text":"{\"type\":\"response.create\", ...}"}
```

- `from` is `client` or `server`; `type` is `text`, `binary`, `close`, `ping`
  or `pong`. A fragmented message is stored once, reassembled; control frames
  sent between its fragments come before it.
- `ts` is when the message's last byte was relayed. Each side's messages are in
  the order that side sent them. Across the two sides, line order and `ts` are
  approximate: a reply can be stored and stamped a moment before the message
  it answers.
- The payload is in `text` for text messages and close reasons that are valid
  UTF-8, and in `base64` otherwise. A close also carries its status `code`.
- `bytes` counts the payload as relayed and `storedBytes` the payload stored.
  `truncated: true` marks a payload cut at the size cap or by the end of the
  connection.

### Size limits and retention

- Each body and each WebSocket message is stored up to 8 MiB and marked
  `truncated` beyond that; the other side still receives all of it.
- The messages file of a WebSocket stops growing at 128 MiB. Further messages
  are counted but not stored, and the WebSocket is marked `truncated`, so a
  long-lived connection keeps its start.
- Streamed responses such as server-sent events, and WebSocket messages, are
  written to the capture as they are relayed. Each chunk reaches the other side
  before it is written to the capture, but the next chunk is read only
  afterwards, so a slow disk slows the stream down.
- A session directory keeps its most recent captures within 512 MiB, deleting
  the oldest to make room. Bodies and messages count against that budget as
  they are written, so when captures still in flight, open WebSockets included,
  fill it on their own, the rest of their bodies and messages is not stored and
  they are marked `truncated`.
- At session start the store of the project and tool is pruned to 1 GiB,
  oldest captures first, across all sessions. Directories are left in place, so
  a running session keeps writing. Files that a gateway stopped in the middle
  of a capture left without a record are removed once nothing has written to
  them for a day. An open WebSocket's files are kept however old they are.
- `enclave cleanup` removes the capture store of the project and tool unless
  `--keep history` is given, and `enclave cleanup --all` removes every store.
  To drop captures without a cleanup, delete files in a session directory;
  deleting the directory of a running session stops its capture until the
  session starts again.

### What full capture cannot see

Full capture covers the same traffic as `requests` mode, the HTTP requests the
proxy terminates, and the WebSocket connections among them:

- Traffic inside other upgraded connections (SPDY for `kubectl exec`, h2c) is
  relayed but not captured; only the handshake is. WebSocket over HTTP/2
  (RFC 8441) is not captured either.
- SSH on port 22 bypasses the proxy and is never recorded.
- Clients that pin certificates or use their own trust store fail in this mode
  instead of being captured.
- With `--allow-all-network` or policy mode `unrestricted`, `full` logs like
  `requests` without storing captures. With `--disable-gateway` or the `qemu`
  backend there is no gateway, so neither requests nor captures are recorded.

### Reading captures

`enclave network log --show-capture <id>` prints the request and the response
as HTTP messages, each followed by the size and location of its body file. It
takes the scope flags of `network log` (`--tool`, `--session`, `--all-running`)
and cannot be combined with `--follow`, `--summary`, `--since`, `--verdict`,
`--domain` or `--type`. For a WebSocket it then lists the messages, `>` for
what the client sent and `<` for what the server sent, after a note with their
count and the messages file; one still open is shown from its open record with
the messages so far. Control characters in headers, bodies and messages are
replaced, so a capture cannot drive the terminal. The gateway can write into its
session directory, so only regular files are read from there: a symlink, which
could point at any file you can read, is refused. `--json` emits the record file
on one line; read the bodies and messages from their files. The files can also
be read directly, for example with `jq . <id>.json`, or
`jq -r 'select(.from == "client") | .text' <id>.messages.jsonl` for what an
agent sent over a WebSocket. HAR export is not supported.

## Per-session Docker networks

Each session gets its own labeled bridge network, in both modes. The gateway
is attached and the tool shares its namespace; sessions started with
`--disable-gateway` attach the tool container. Inspect it with:

```bash
enclave ps --json
# ... "network": {"name": "...", "subnet": "172.30.0.0/28"}
```

- Restricted gateways drop unsolicited inbound IPv4 and IPv6 traffic. Only
  loopback, established or related replies, and published ports (including
  OAuth callbacks) get in; DNS and proxy listeners stay unexposed. Unrestricted
  sessions have no inbound filter, with or without a gateway.
- Docker 29 and newer allocate a small dynamic IPv4 prefix per session. Older
  daemons use the stock address pools, which can limit concurrent networks; if
  they run out, upgrade or set `default-address-pools`.
- Podman specifics are in
  [Podman per-session networks](backends.md#per-session-networks).

Lifecycle:

- The network lives as long as the session container; a stopped background
  session keeps it until `enclave stop`.
- After the session exits, its gateway is stopped and its published ports are
  released: by `enclave attach` if attached, otherwise at the next session
  start or by `enclave cleanup --ephemeral`.
- Teardown waits for asynchronous container removal (common with Podman).
  Waits over one second report the reason and retry limit; the limit counts
  retries, so engine commands can extend the wait.
- A network left behind (for example after `kill -9` of enclave) is removed at
  the next session start or by `enclave cleanup --ephemeral` once it is an hour
  old and has no endpoints.

Container-to-container access is not a compatibility contract. As an
unsupported integration, `docker network connect <network-name> <peer>` can
attach a peer to the network from `enclave ps --json`. Enclave does not manage
or authorize it, the network cannot be removed until it disconnects, and a
restricted gateway still admits it only on published ports.

Upgrading from releases that used the default bridge: see
[Upgrade notes](install.md#upgrade-notes).
