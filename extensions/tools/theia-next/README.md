# Theia Next

Runs an Enclave container with `sleep infinity` and auto-launches the host
`theia-next` (preview) desktop IDE attached to it via the devcontainer protocol.

The IDE process lives on the host; the container provides the dev environment
that Theia Next connects into. Theia's AI features call out through the
enclave gateway, so the same secret-injection and allowlist rules apply.

## Prerequisites

The `theia-next` CLI launcher must be on the host `PATH`. Package installs such as
the .deb do not create it. Download [Theia IDE Next](https://github.com/eclipse-theia/theia-ide/releases/tag/next) and start the AppImage,
which offers to install the launcher, or run `Theia IDE: Create CLI Launcher`
from within the IDE. Without the launcher the container still starts, but the
IDE does not open.

## Usage

```bash
enclave --tool theia-next        # start the container and open the IDE (one step)
enclave theia-next <container>   # reattach the IDE to an already-running container
```

Because the container's entrypoint is `sleep infinity` and the IDE launches on
the host, this profile has no interactive foreground mode: `enclave --tool
theia-next` runs detached automatically, prints the container name, and opens
the IDE. Use `enclave theia-next <container>` to reattach later (the name may be
omitted when exactly one enclave container is running).

## Building Theia in the Container

To build Theia itself in the container (`npm ci`, `npm run build`), enable the
opt-in `theia-dev` feature for this tool. It provides the headers
`native-keymap` and `keytar` need and the libraries and Xvfb to run the
Electron app headless (see [theia-dev](../../features/theia-dev/README.md)).
Add this to `~/.config/enclave/config.json` and start the next session with
`--rebuild`:

```json
{ "tool_overrides": { "theia-next": { "features": ["+theia-dev"] } } }
```

This tool's allowlist includes `electronjs.org`, so `@electron/rebuild` can
download Electron headers, and `schemastore.org`, so `@theia/core` can download
the JSON schema catalog.

## Configuration

- **Command**: `sleep infinity`
- **Config directory**: `~/.theia-ide-next` (the folder the container backend uses)
- **postStart.openIDE**: `theia-next`. Triggers the host launcher once the
  container is running.

## Extensions

Settings and keymaps are always read from the host's Theia config. Extensions
run in the backend inside the container and come from two places:

- On attach, Theia asks the container backend to install every extension
  installed on the host. It downloads them from Open VSX by ID, so extensions
  that are not on Open VSX (for example installed from a VSIX file) or have no
  Linux build are skipped without notice.
- With host config passthrough, Enclave copies the host's
  `~/.theia-ide-next/deployedPlugins/` into the container at session start, which also
  covers those extensions:

  ```bash
  enclave --tool theia-next --host-config passthrough
  ```

  To enable it permanently for this tool only, set
  `"tool_overrides": {"theia-next": {"host_config": "passthrough"}}` in
  `~/.config/enclave/config.json`. Extensions with native code built for macOS
  or Windows do not run in the Linux container.

Without passthrough, extensions installed in the container persist in the
per-project config store (`~/.theia-ide-next`). With passthrough, Enclave
rebuilds that store from the host on every start, so the container always gets
the host's extensions and extensions installed only in the container are
removed. Install extensions on the host instead. Backend state such as extension
data, custom AI prompts, and chat history is kept (`sandbox.statePaths`).

Every unnamed session of this tool uses the project's default config store,
so chat history and workspace state survive `--rebuild` and new containers.
Only a session started while another one is running gets its own store.

Chats from earlier Enclave versions stay in numbered config stores next to
the default one. To keep them, stop the session and copy one into the default
store once. `enclave info --tool theia-next` prints the default store as
`Config:`:

```sh
cd "$(dirname "<Config path from enclave info>")"
cp -a <n>/. default/
```

## API Keys

| Variable | Purpose |
|----------|---------|
| `ANTHROPIC_API_KEY` | Anthropic API access for Theia AI features |
| `OPENAI_API_KEY` | OpenAI API access for Theia AI features |
| `GEMINI_API_KEY` | Google Gemini API access for Theia AI features |

Theia's Google provider also reads `GEMINI_API_KEY`, although its preference
description only mentions `GOOGLE_API_KEY`. Set `GEMINI_API_KEY` on the host;
`GOOGLE_API_KEY` is not forwarded into the container.

## Other AI Providers

Configure providers in Theia as described in the
[Theia AI documentation](https://theia-ide.org/docs/user_ai/). Enclave does not
declare hosts or keys for the following providers, so they need extra setup:

- **Custom OpenAI- and Anthropic-compatible endpoints**, for example
  OpenRouter: allow the endpoint's host, per run with
  `enclave --tool theia-next --allow-domain openrouter.ai` or permanently with
  `allow_domains` in global or project config, and set the key on the model
  entry. `"apiKey": true` does not work: inside the container the global OpenAI
  and Anthropic keys are placeholders that the gateway only releases to their
  own provider's hosts.
- **Ollama** on the host: forward its port with `--bridge-port 11434`. On
  Linux with Docker Engine, Ollama must listen on the Docker bridge IP (set with
  `OLLAMA_HOST`) and the firewall must allow the port; see
  [Linux: host service configuration](../../../docs/networking.md#linux-host-service-configuration).
- **llamafile**: letting Theia start the llamafile inside the container is
  recommended, since it needs no network setup. Put the file in the project
  directory, which is mounted at the same path, and make it executable. A
  llamafile running on the host would need its port bridged like Ollama.
- **Hugging Face** (experimental): allow `huggingface.co`, then set the key in
  Theia's settings or pass `HUGGINGFACE_API_KEY` with `--pass-env`.

## Sign-in callbacks

Theia's backend runs in the container, so an OAuth sign-in redirects the host
browser to a listener on the container's `127.0.0.1`. Every session publishes
these ports on the host's `127.0.0.1` and forwards them into the container, so
sign-in needs neither `-p` nor pasting the redirect URL:

| Sign-in | Callback | When the host port is taken |
|---------|----------|-----------------------------|
| ChatGPT | `localhost:1455` | Not published, with a warning; paste the redirect URL into Theia instead |
| Remote MCP servers | `127.0.0.1:28932` | The next free port up to 28996, passed to Theia as `THEIA_MCP_OAUTH_CALLBACK_PORT` |

- OpenAI's client registration fixes port 1455. A session holds it until it
  stops, so a second Theia session falls back to pasting, and Codex, OpenCode,
  or Pi start without the mapping and cannot complete a ChatGPT browser login.
  `enclave ps` lists the sessions that publish ports.
- A moved MCP port changes the redirect URI. Servers with a configured
  `clientId`, and clients Theia registered for the old port, reject it; sign in
  from the session that got 28932.
- Shell sessions (`enclave shell`) do not start Theia and publish neither
  port.

Theia keeps these sign-ins in `~/.theia-ide-next/oauth-credentials/`. Enclave
mounts that directory from the shared auth store (`sandbox.sharedAuthDirs`), so
a sign-in survives restarts and carries over to sessions in every project. Your
host Theia's sign-ins are never copied in; sign in once inside Enclave. With
`--auth-scope project` the sign-in stays per project, and `--ephemeral` discards
it. `--auth-name` selects a separate identity. Details:
[Shared auth directories](../../../docs/runtime/stores.md#shared-auth-directories).

The backend also fetches the MCP server's OAuth metadata, registers the client,
and exchanges tokens from inside the container, so allow the MCP server's host
and its authorization server's hosts. The authorization server is often on a
different host; the `authorization_servers`, `token_endpoint`, and
`registration_endpoint` entries of the server's metadata name them, and
`enclave network log` shows blocked requests. The sign-in page itself opens in
the host browser and needs no entry:

```bash
enclave --tool theia-next \
  --allow-domain mcp.example.com --allow-domain auth.example.com
```

## Skills

Enclave composes [managed skills](../../../docs/tool-config.md#managed-skills),
including the bundled `enclave-help`, into `~/.theia-ide-next/skills`, which
Theia reads as user skills. Enclave rebuilds that directory on every start and
mounts it read-only unless host config passthrough is on, so add skills on the
host as described there. With passthrough, the host's
`~/.theia-ide-next/skills/` is included too.

Theia also reads skills from `~/.agents/skills`, where its AI registry installs
them. Enclave does not persist `~/.agents`, so anything there is lost with the
container; keep skills you need across sessions as managed skills.

`enclave-help` reads the docs bundled at `/usr/share/doc/enclave`, which is
outside the workspace. The agent needs shell access (the Coder agent has it in
yolo sessions, see [IDE preferences](#ide-preferences)) or the path in the
`ai-features.workspaceFunctions.allowedExternalPaths` preference. With
`--no-yolo`, Enclave sends no preferences, so set that one in Theia's own
settings.

## IDE preferences

When Enclave opens the IDE, it passes session preferences with
`--session-preference`. They let the in-IDE agent act without per-action
confirmation, so they are sent only in yolo sessions (the default). With
`--no-yolo` nothing is sent, not even your overrides.

| Preference | Built-in default |
|------------|------------------|
| `ai-features.AiEnable.enableAI` | `true` |
| `ai-features.agentMode.enabled` | `true` |
| `ai-features.chat.defaultChatAgent` | `"Coder"` |
| `ai-features.chat.defaultToolConfirmation` | `"always_allow"` |
| `ai-features.chat.toolConfirmation` | `{"shellExecute": "always_allow"}` |
| `ai-features.agentSettings` | `{"Coder": {"capabilityOverrides": {"shell-execution": true}}}` |

Overrides, highest wins:

1. Project: `~/.config/enclave/projects/<hash>/config.json` under
   `{"theia":{"preferences":{...}}}`
2. Global: `~/.config/enclave/tools/theia/preferences.json` (flat map)
3. Built-in defaults

An override replaces a preference's whole value (objects are not merged), and
a default can be changed but not removed. On macOS the config root differs; see
[Host directories](../../../docs/configuration.md#host-directories).

The override files are shared with the `theia` tool; both variants read
`tools/theia/preferences.json` and the same `theia` key in project config.

## Files

| File | Purpose |
|------|---------|
| `spec.yaml` | Extension manifest (metadata, sandbox behavior, network, credentials) |
| `install.sh` | No-op (Theia installs at attach time) |
| `gateway-allowlist.conf` | DNS allowlist for network isolation |
| `entrypoint.d/setup.sh` | Runtime setup (creates config dir) |
| `skills/enclave-help/SKILL.md` | Bundled skill that answers questions from the Enclave docs |
