# Changelog

<!-- Not edited in PRs, except the release-prep PR. Notes come from PR descriptions at release time, see docs/DEV.md#releases. -->

## 1.0.2 - 2026-12-23

### Breaking changes

- At session start Enclave removes Anthropic API keys from Claude config,
  including Console keys, and deletes Claude's `backups/` once per store.
  [#271](https://github.com/eclipse-enclave/enclave/pull/271)
  - Before upgrading, list the backups of all projects and sessions with
    `find ~/.local/state/enclave -path '*/claude/*' -type d -name backups`
    (on macOS, search
    `~/Library/Application Support/org.eclipse.enclave/state`). `enclave info`
    only shows the default stores. Copy the backups you want to keep to another
    location. Set `ANTHROPIC_API_KEY` on the host or in a secrets file.
- Sessions stop at startup if Enclave cannot prepare the auth store.
  [#271](https://github.com/eclipse-enclave/enclave/pull/271)
  - If the error names a malformed file such as `.claude.json`, repair or remove
    it in the Claude config store or shared auth store.
- Git hooks and submodule config are read-only in sessions, including hooks
  under `core.hooksPath` in the project. Hook installers such as
  `pre-commit install`, husky and lefthook fail there.
  [#276](https://github.com/eclipse-enclave/enclave/pull/276)
  - If a hook installer reports `Read-only file system`, run it on the host
    instead, for example `pre-commit install`.
- Sessions refuse to start if `core.hooksPath` or a Git config include names a
  missing or symlinked path in a directory that is writable in the session, or
  if the default hooks directory there is a symlink.
  [#276](https://github.com/eclipse-enclave/enclave/pull/276)
  - Create missing paths on the host or remove the config entry. For linked
    hooks, replace the symlink with `git config core.hooksPath .githooks` using
    your actual directory. Point `include.path` at a regular file.
- A session in a linked Git worktree no longer starts if the main repository
  path contains a colon. It stops with `fatal: not a git repository`. With
  SELinux enforcing, such a path already failed before.
  [#271](https://github.com/eclipse-enclave/enclave/pull/271)
  - Use a main repository path without colons, commas, double quotes or line
    breaks. Check the path named in the `gitdir` or `commondir` warning.
- `--allow-all-network` now logs HTTP and HTTPS on ports 80 and 443 in
  `enclave network log` without restricting traffic. Even `--no-rebuild` needs a
  gateway image. Enclave now also sets `SSL_CERT_FILE`, `REQUESTS_CA_BUNDLE`,
  `GIT_SSL_CAINFO` and `NODE_EXTRA_CA_CERTS` in these sessions, unless
  `--disable-gateway` is set.
  [#207](https://github.com/eclipse-enclave/enclave/pull/207)
  - Allow a build first, or add `--disable-gateway` to run unrestricted without
    logging (`"disable_gateway": true` in config).
- The gateway now reserves container ports 15080 and 15443 instead of 8080 and
  8443. Publishing either new port with `-p` prevents startup.
  [#207](https://github.com/eclipse-enclave/enclave/pull/207)
  - Change the server port and the container side of `-p`. Only for unrestricted
    sessions, `--allow-all-network --disable-gateway` frees both.
- Enclave ignores a project `.env` unless it resolves to a regular file inside
  the project. The same applies to devcontainer `runArgs --env-file`.
  [#271](https://github.com/eclipse-enclave/enclave/pull/271),
  [#275](https://github.com/eclipse-enclave/enclave/pull/275)
  - Move the file inside the project or use `--pass-env NAME`. For both `.env`
    and `--env-file`, use relative symlinks. Absolute links are ignored even
    when their targets are inside the project.
- Project `.env`, devcontainer `containerEnv` and `runArgs` no longer set proxy
  or TLS trust variables such as `HTTP_PROXY`, `NO_PROXY`, `NODE_EXTRA_CA_CERTS`
  or `SSL_CERT_FILE`.
  [#271](https://github.com/eclipse-enclave/enclave/pull/271),
  [#275](https://github.com/eclipse-enclave/enclave/pull/275)
  - Set them on the host and pass each with `--pass-env NAME`. While the gateway
    runs, Enclave sets `SSL_CERT_FILE`, `REQUESTS_CA_BUNDLE`, `GIT_SSL_CAINFO`
    and `NODE_EXTRA_CA_CERTS` itself, so your own values for these four only
    take effect with `--allow-all-network --disable-gateway`.
- `PROJECT_DIR`, `HOST_PROJECT_DIR`, `TOOL`, and `ENCLAVE_*` values from a
  project `.env` file and from devcontainer `--env` and `--env-file` arguments
  are now ignored, with a warning naming each dropped key and its source.
  Devcontainer `containerEnv` now warns about these keys too.
  [#226](https://github.com/eclipse-enclave/enclave/pull/226)
  - Rename the variables in the project and wherever they are used.
- Devcontainer `runArgs` ignores bare `-e NAME` and `--env NAME`.
  `${localEnv:NAME}` expands to an empty string except for `HOME`, `USER`,
  `LOGNAME`, `LANG`, `LC_ALL`, `LC_CTYPE`, `TZ`, `TERM`, `COLORTERM` and `PATH`.
  [#275](https://github.com/eclipse-enclave/enclave/pull/275)
  - Use `-e NAME=value` for literals. `--pass-env NAME` keeps the host
    variable's name. To replace `"D": "${localEnv:DATABASE_URL}"`, remove that
    entry, run `export D="$DATABASE_URL"` on the host and pass `--pass-env D`.
- Devcontainer builds stop with an error if the Dockerfile, context,
  `.dockerignore` or `.containerignore` is outside the project. This includes
  the legacy `dockerFile` and `context` settings.
  [#273](https://github.com/eclipse-enclave/enclave/pull/273)
  - Move the build inputs into the project or use a prebuilt `image`.
- `ssh-init` keys move from `~/.cache/enclave/ssh/` to `~/.config/enclave/ssh/`.
  On macOS they move from `~/Library/Caches/org.eclipse.enclave/ssh/` to
  `~/Library/Application Support/org.eclipse.enclave/config/ssh/`.
  `cleanup --all` keeps them.
  [#245](https://github.com/eclipse-enclave/enclave/pull/245)
  - Update scripts. The next session, `ssh-init` or `cleanup --all` moves
    existing keys on the same filesystem. If the cache and config roots are on
    different filesystems, sessions cannot start until you move the SSH
    directory manually. The error names both paths. If both directories hold
    keys, `cleanup --all` stops. Compare the keys, then remove the old
    directory. If you need to run `cleanup --all` before that, add
    `--keep cache`.
- Extension fetches ignore repository Git settings and `GIT_*` variables except
  `GIT_CONFIG_GLOBAL`, `GIT_CONFIG_SYSTEM` and `GIT_CONFIG_NOSYSTEM`.
  [#274](https://github.com/eclipse-enclave/enclave/pull/274)
  - Set `core.sshCommand`, `http.sslCAInfo`, `core.askPass` or
    `url.<base>.insteadOf` in global Git config instead.
- `review-target` lists uncommitted changes to filtered files such as Git LFS as
  `filtered` without a diff, including additions, deletions and renames. Missing
  objects in partial clones now cause an error.
  [#274](https://github.com/eclipse-enclave/enclave/pull/274)
  - Review filtered files separately. In a partial clone, `unable to read` can
    mean Git lacks trees or file contents. Use a full clone, or run
    `git diff main...origin/feature >/dev/null` in a trusted clone with the same
    range you plan to review, then retry. A plain `git fetch` may not download
    the missing objects.

### Added

- `enclave run`, `shell`, `exec` and tool arguments after `--` now work without
  a terminal, for example in scripts, pipelines, CI and cron. A TTY is allocated
  only when stdin and stdout are both terminals. Otherwise stdin is passed
  through, stdout carries only the command's output, and Enclave's own messages
  go to stderr.
  [#258](https://github.com/eclipse-enclave/enclave/pull/258)
- New `--disable-gateway` flag (config key `disable_gateway`) runs sessions with
  `--allow-all-network` without the gateway and without a network log.
  [#207](https://github.com/eclipse-enclave/enclave/pull/207)
- Capture HTTP request and response headers and bodies with the opt-in
  `--network-log=full` mode in restricted sessions, and inspect an exchange with
  `enclave network log --show-capture`. Secrets the gateway releases are stored
  as placeholders. Encoded bodies are forwarded unchanged and left out of the
  capture. Project cleanup removes captures unless `--keep history` is selected.
  [#173](https://github.com/eclipse-enclave/enclave/pull/173)
- Full network capture now records WebSocket messages in both directions,
  including connections that are still open. Inspect them with
  `enclave network log --show-capture`.
  [#211](https://github.com/eclipse-enclave/enclave/pull/211)
- While capturing, WebSocket compression offers are removed. If an upstream
  negotiates an extension anyway, frames are forwarded unchanged and messages
  are not stored.
  [#211](https://github.com/eclipse-enclave/enclave/pull/211)
- The network log now records upgraded connections that are still open when the
  gateway restarts or stops.
  [#211](https://github.com/eclipse-enclave/enclave/pull/211)
- New `enclave img import` copies a host screenshot, clipboard image, or image
  file into the project's image inbox, which sessions started with
  `--image-inbox` see read-only at `/mnt/host-images`. Within 60 seconds of an
  import, `Ctrl+V` pastes the image natively in Claude Code, Pi, and OpenCode
  (PNG only in OpenCode). It prints the image's container path, or a JSON result
  with `--json`, for scripts.
  [#230](https://github.com/eclipse-enclave/enclave/pull/230)
- `host_env` sets environment variables on the host-side engine client for agent
  sessions and `attach`, without passing them into the container. Keys merge
  across global, project and tool-specific configuration, enabling terminal
  tools to recognize sandboxed agents.
  [#191](https://github.com/eclipse-enclave/enclave/pull/191)
- `enclave config --json` reports the new `host_env` option with kind
  `string_map`. `schemaVersion` remains `"1"`; consumers must skip options with
  unrecognized kinds.
  [#191](https://github.com/eclipse-enclave/enclave/pull/191)
- Command extensions (`kind: command`) ship host commands without a container
  side, so a standalone `enclave <verb>` no longer has to be wrapped in a
  feature. Manage them with `enclave commands list|add|update|remove`.
  [#202](https://github.com/eclipse-enclave/enclave/pull/202)
- `disabled_commands` in the global config turns off individual user or
  extension commands without removing the extension that ships them.
  [#202](https://github.com/eclipse-enclave/enclave/pull/202)
- The extension `list --json` and result envelopes can report `kind: "command"`.
  `schemaVersion` remains `"1"`; consumers that switch on `kind` must tolerate
  the new value.
  [#202](https://github.com/eclipse-enclave/enclave/pull/202)
- `enclave info` shows the paths of the secrets files and whether each exists.
  [#237](https://github.com/eclipse-enclave/enclave/pull/237)
- The `.deb` and `.rpm` packages ship AppStream metadata, so software centers
  show Enclave's license and project links once it is installed.
  [#252](https://github.com/eclipse-enclave/enclave/pull/252)
- Theia and Theia Next now get Enclave's managed skills, including the
  `enclave-help` skill for questions about Enclave.
  [#256](https://github.com/eclipse-enclave/enclave/pull/256)
- The docs now explain how to ask your agent about Enclave from inside a session
  with the bundled `enclave-help` skill.
  [#257](https://github.com/eclipse-enclave/enclave/pull/257)

### Changed

- `enclave network apply` skips running unrestricted sessions, and
  `enclave network status` lists them as unrestricted.
  [#207](https://github.com/eclipse-enclave/enclave/pull/207)
- Servers in restricted sessions can now use ports 8080 and 8443: the gateway
  proxy moved to ports 15080 and 15443 and only accepts connections from inside
  the session.
  [#207](https://github.com/eclipse-enclave/enclave/pull/207)
- A mount path the container engine cannot take stops the session with an error
  naming the path. This applies to a comma, double quote or line break, and also
  to a colon for cache directories and for bind mounts on hosts with SELinux
  enforcing.
  [#271](https://github.com/eclipse-enclave/enclave/pull/271)
- Extension names, descriptions, spec values and file names now print with
  non-printable characters shown as `?` in listings, `add` and `update`
  summaries, `validate-extensions`, warnings and `--help`. `--json` output keeps
  the original values.
  [#272](https://github.com/eclipse-enclave/enclave/pull/272)
- `add` and `update` refuse extensions with file names that are not printable
  UTF-8 or host command names with blank characters. Such host commands, user
  commands and extension directories placed by hand are skipped with a warning.
  Rename the affected files, commands or directories.
  [#272](https://github.com/eclipse-enclave/enclave/pull/272)
- `enclave review-target` takes only checkout settings from Git config, and
  removes its temporary files on Ctrl-C.
  [#274](https://github.com/eclipse-enclave/enclave/pull/274)
- `theia-dev` installs the Electron runtime libraries and Xvfb, so Theia and
  other Electron apps run headless with `xvfb-run -a`.
  [#265](https://github.com/eclipse-enclave/enclave/pull/265)
- `theia-dev` allows the domains a Theia build downloads from, so it works with
  tools other than `theia` and `theia-next`.
  [#265](https://github.com/eclipse-enclave/enclave/pull/265)
- `theia-dev` moves the Nx cache to `/tmp`, so Theia 1.77 and older build in a
  linked worktree.
  [#265](https://github.com/eclipse-enclave/enclave/pull/265)

### Fixed

- The RPM and Debian packages accept Podman instead of requiring Docker and
  buildx. Docker remains the default when neither engine is installed.
  [#203](https://github.com/eclipse-enclave/enclave/pull/203)
- When Docker's buildx plugin is missing and Podman is installed, the error
  suggests switching to the podman backend.
  [#203](https://github.com/eclipse-enclave/enclave/pull/203)
- Restricted-network sessions now start on rootless Podman hosts enforcing the
  stock dnsmasq AppArmor profile. Gateway startup failures show dnsmasq
  validation errors.
  [#196](https://github.com/eclipse-enclave/enclave/pull/196)
- Stopped orphan gateways are reclaimed during session startup and
  `cleanup --ephemeral` after one minute. Cleanup continues when an individual
  gateway cannot be removed and reports the failure.
  [#196](https://github.com/eclipse-enclave/enclave/pull/196)
- Auto-assigned host ports (`-p 0:<port>` and extension ports with
  `hostAllocation: auto`) now work with Podman. Sessions that used them failed
  to start.
  [#204](https://github.com/eclipse-enclave/enclave/pull/204)
- Sessions whose gateway forwards to Docker's embedded DNS (`127.0.0.11`) can
  resolve domains again; setting up the transparent proxy no longer drops
  Docker's DNS rule.
  [#240](https://github.com/eclipse-enclave/enclave/pull/240)
- Restricted sessions resolve names through the gateway's DNS and its allowlist,
  no longer by querying Docker's embedded DNS (`127.0.0.11`) directly.
  [#240](https://github.com/eclipse-enclave/enclave/pull/240)
- Reloading the network policy with `enclave network apply` no longer adds
  duplicate forwarding rules for OAuth callback and IDE bridge ports.
  [#240](https://github.com/eclipse-enclave/enclave/pull/240)
- A restricted gateway now fails to start or reload when it cannot install the
  rules that route web traffic through its proxy.
  [#225](https://github.com/eclipse-enclave/enclave/pull/225)
- A session no longer fails to start when the OAuth callback port that Enclave
  maps automatically is in use, for example by another Codex, OpenCode, or Pi
  session. It starts without the mapping and names the port in a message. A port
  mapped with `-p` still has to be free.
  [#241](https://github.com/eclipse-enclave/enclave/pull/241)
- A `GIT_DIR` exported in the shell no longer makes Enclave use another
  repository's project config and state.
  [#208](https://github.com/eclipse-enclave/enclave/pull/208)
- A second session of a project started through a symlinked path now gets its
  own config store instead of sharing the first session's.
  [#208](https://github.com/eclipse-enclave/enclave/pull/208)
- If rebuilding the config store from generated config fails partway, the error
  names a backup of the previous store contents to restore from.
  [#222](https://github.com/eclipse-enclave/enclave/pull/222)
- A FIFO, socket, or device file in the config store no longer blocks the
  launch: outside preserved paths it is removed with the old contents, and in a
  preserved path the overlay stops with an error before the store changes.
  [#222](https://github.com/eclipse-enclave/enclave/pull/222)
- Adding or removing a feature no longer reinstalls the features ordered before
  it when the image rebuilds. The first build after upgrading still reinstalls
  every feature once.
  [#198](https://github.com/eclipse-enclave/enclave/pull/198)
- `enclave tools|features update --ref` now switches an extension to the
  requested ref even when that ref points at the installed commit.
  [#242](https://github.com/eclipse-enclave/enclave/pull/242)
- Setting `ENCLAVE_FEATURE_INSTALL_STRICT=1` now makes a failing feature install
  abort the image build, as documented. Before, the variable never reached the
  build, so anyone who already exports it will now see such failures stop the
  build.
  [#246](https://github.com/eclipse-enclave/enclave/pull/246)
- Claude sessions no longer leave a root-owned `ide` directory in the project's
  Claude config store when the IDE bridge is active.
  [#248](https://github.com/eclipse-enclave/enclave/pull/248)
- Theia AI chat history and workspace state now survive `--rebuild` and new
  containers.
  [#254](https://github.com/eclipse-enclave/enclave/pull/254)
  - Chats from earlier versions stay in numbered config stores next to the
    default one. To keep them, stop the session and copy one store into
    `default/` once, as described in the
    [Theia README](https://github.com/eclipse-enclave/enclave/blob/main/extensions/tools/theia/README.md).
- DNS denials at session shutdown now appear in the network log.
  [#234](https://github.com/eclipse-enclave/enclave/pull/234)
- Git over HTTPS now trusts the gateway CA when the gateway intercepts TLS.
  [#173](https://github.com/eclipse-enclave/enclave/pull/173)
- Oversized request paths and other long fields no longer hide an event from
  `enclave network log`: they are shortened with a `...[truncated]` marker.
  [#173](https://github.com/eclipse-enclave/enclave/pull/173)
- `enclave tools|features add` no longer claims that the next run rebuilds the
  image regardless of whether that run uses the extension. The note now names
  the tool or the enabled feature.
  [#202](https://github.com/eclipse-enclave/enclave/pull/202)

## 1.0.1 - 2026-10-31

### Fixed

- Windows zip archives now include the license and notice files.
  [#194](https://github.com/eclipse-enclave/enclave/pull/194)

## 1.0.0 - 2026-10-30

First release of Eclipse Enclave, a sandbox for running agentic coding tools.

### Highlights

- Built-in tools: Claude Code, Codex, Copilot, OpenCode, Pi and Theia. More tools and features
  are in [enclave-extensions](https://github.com/eclipse-enclave/enclave-extensions).
- Runs on Docker (rootful) or Podman (rootless); the `qemu` backend is experimental.
- Network access goes through a gateway with an allowlist and an audit log
  (`enclave network log`).
- Linux and macOS binaries, deb and rpm packages; on Windows, a launcher for WSL2.
- Standalone binaries update themselves with `enclave self-update`, from the `stable` or the
  `rolling` channel.

### Upgrading from a rolling build

- The Mistral Vibe tool (`mistral-vibe`) and the features `debug-tools`, `shell-extras` and
  `playwright` (now `playwright-mcp`) moved to
  [enclave-extensions](https://github.com/eclipse-enclave/enclave-extensions). A configuration
  that still names one of them fails with "unknown tool" or "unknown features"; install it from
  enclave-extensions.
  [#183](https://github.com/eclipse-enclave/enclave/pull/183)
- `devtools` no longer contains Go, Enclave's Go linters or `rpm`, and the image no longer
  contains `debhelper`, `fakeroot` or `lintian`. Go is in the new `golang-dev` feature, off by
  default; the rest is in the enclave-extensions features `enclave-dev`, `rpm-dev` and `deb-dev`.
  [#183](https://github.com/eclipse-enclave/enclave/pull/183)
- `node-dev` no longer installs `eslint`, `prettier`, `ts-node`, `nodemon` or `@types/node`
  globally; it keeps `typescript`, `yarn` and `pnpm`. Run project-local tools with `npx`.
  [#183](https://github.com/eclipse-enclave/enclave/pull/183)
- `native-build-deps` is now called `theia-dev`, and `--playwright-mcp` was removed. A config
  file that still sets `playwright_mcp` is ignored, so Playwright MCP is gone until you install
  `playwright-mcp` from enclave-extensions and enable it with `--features playwright-mcp`.
  [#183](https://github.com/eclipse-enclave/enclave/pull/183)
- `enclave status` and `--session-monitor` were removed, together with the tmux session inside
  the container. A config file that still sets `session_monitor` is ignored.
  [#190](https://github.com/eclipse-enclave/enclave/pull/190)
