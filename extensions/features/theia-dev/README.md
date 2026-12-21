# theia-dev

Builds and runs Eclipse Theia and other Electron apps in the container: the
headers their native Node.js modules need, the libraries the Electron binary
loads, Xvfb for a virtual display, and the domains a Theia build downloads
from. The base image already ships the compiler toolchain (`build-essential`,
`pkg-config`, `python3`). Opt-in (disabled by default). Formerly
`native-build-deps`.

To enable it only for the Theia tools, add this to
`~/.config/enclave/config.json`:

```json
{
  "tool_overrides": {
    "theia": { "features": ["+theia-dev"] },
    "theia-next": { "features": ["+theia-dev"] }
  }
}
```

Run the Electron app headless under `xvfb-run -a`, directly or through
Playwright's `_electron.launch()`.

**Priority**: 75

## Packages

| Package | Purpose |
|---------|---------|
| `libx11-dev` | X11 client library headers |
| `libxkbfile-dev` | XKB keyboard file library headers (`native-keymap`) |
| `libsecret-1-dev` | Secret Service API headers (`keytar`) |
| `libgtk-3-0` | GTK 3, which the Electron binary links |
| `libnss3`, `libasound2`, `libgbm1` | Other libraries the Electron binary links |
| `xvfb` | Virtual X display |
| `xauth` | Needed by `xvfb-run` |

Native modules probe for the headers with `pkg-config` at `npm install` time.
On Debian 13 and Ubuntu 24.04, apt installs the `t64` variants of `libgtk-3-0`
and `libasound2`.

## Domains

| Domain | Used by |
|--------|---------|
| `schemastore.org` | The JSON schema catalog `@theia/core` downloads on install |
| `open-vsx.org`, `openvsx.eclipsecontent.org` | Built-in VS Code extensions (`npm run download:plugins`) |
| `electronjs.org` | Electron headers for native module rebuilds (`npm run build:electron`) |

## Environment

Nx 22.7 to 23.x (Theia 1.77 and older) keep the cache and task DB in the main
clone when run in a linked worktree. Enclave does not mount the main clone, so
Nx fails with `Permission denied`. `NX_CACHE_DIRECTORY` and
`NX_WORKSPACE_DATA_DIRECTORY` point to `/tmp` instead. Nx 24 does not need
them.

The variables apply to every Nx workspace in the session and take precedence
over `cacheDirectory` in `nx.json`. The Nx cache therefore does not survive the
container. Theia configures no cacheable Nx tasks, so it loses nothing.
