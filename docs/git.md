# Git in the sandbox

How Enclave sets up Git identity in the container, which Git config files it
protects from the agent, and what that protection does not cover.

## Identity

Every session, even outside a repository, needs a complete author and
committer identity. If it is incomplete, or host Git config cannot be read,
startup fails; Enclave never invents one. Sources:

| Source | Notes |
|--------|-------|
| Host global config (`user.name`, `user.email`) | Git reads `~/.gitconfig` and `$XDG_CONFIG_HOME/git/config` (default `~/.config/git/config`), or `$GIT_CONFIG_GLOBAL` instead when set. Included files are resolved on the host, including `includeIf gitdir` rules for the project. Host system Git settings can supply missing global values |
| The project's Git config | Repository-local and worktree settings take precedence over global ones |
| Session `GIT_AUTHOR_*` and `GIT_COMMITTER_*` variables | Supply them through the project's `.env`, devcontainer `containerEnv`, or tool/feature environment variables |

- Variables exported in the host shell, and devcontainer `runArgs`
  `--env`/`-e`/`--env-file` values, are not considered.
- The identity is written to the container's Git config, never to the
  project's `.git/config`; `user.useConfigOnly` stops Git from guessing later.
- A host `~/.gitconfig` is mounted read-only and copied in for aliases and
  preferences; edits to the copy do not reach the host.

## Signing

`commit.gpgsign` and `tag.gpgsign` are always disabled in the container,
because host GPG and SSH signing keys are not available there. Signatures
therefore cannot tell an agent's pushes from yours; see
[SSH keys](auth.md#ssh-keys).

## Config protection

Existing Git config files and hooks directories are mounted read-only even
when the project is writable. The rest of the Git metadata stays writable, so
staging and committing still work. Protection is always enabled.

Protected files and directories:

- The current repository's `.git/config` and `config.worktree`, including those
  of the main and sibling linked worktrees.
- Config files discovered through Git's includes.
- Exposed global and system config files discovered through Git, including
  empty global files and empty files selected by `GIT_CONFIG_SYSTEM`. Empty
  system files at Git's compiled-in default path are not discovered.
- A project-root `.gitconfig`, only if Git reads or includes it. Its filename
  alone does not make it active configuration.
- Linked-worktree pointer files.
- The hooks directories, as a whole: `hooks` in the common Git directory and
  the directory `core.hooksPath` names. That includes a `core.hooksPath`
  inside the worktree, such as `.husky` or `.githooks`. The default directory
  stays protected while `core.hooksPath` is set, because Git uses it again
  once the setting is removed. Hook files cannot be added, changed, renamed,
  or removed.
- For every submodule repository under `.git/modules`, including nested ones:
  its `config`, `config.worktree`, pointer files, hooks directory, and the
  `.git` file of its worktree.

Containing directories are anchored with writable bind mounts, so renaming a
parent cannot bypass the protection. Protection covers exposed bind-mount
aliases without exposing otherwise unmounted host files; on Docker this
includes aliases introduced by devcontainer `runArgs`.

Make changes to protected config files and hooks on the host and restart the
session.

A session refuses to start when a path Git reads could be created or replaced
from inside the session:

- A config `include.path` or `includeIf` target is missing in a directory the
  session can write, or is reached through a symlink there. The error names
  the file and the config entry that includes it. This applies to submodule
  config too.
- The directory `core.hooksPath` names is missing in such a directory or
  reached through a symlink there, or the default hooks directory is.

A symlink counts when it is the path itself or any directory on the way to
it, because the session could replace the link. Include targets that no
writable mount exposes, such as an optional `~/.gitconfig.local`, do not
refuse the start.

Create the file or directory on the host, replace the symlink with a regular
file or directory, or remove the config entry. A missing default hooks
directory is not an error: Enclave creates it empty on the host, which does
not change what Git does.

### Commands that fail or partly succeed

In-container `git config --local` and `--worktree` writes to existing files
fail. Commands that write repository config can fail or complete only part of
their work:

| Command | Effect |
|---------|--------|
| `git remote add`, `git submodule update --init`, upstream setup | Can fail |
| Hook installers such as `pre-commit install`, `husky`, or `lefthook install`; edits to hook scripts | Fail. Install and edit hooks on the host |
| `git push -u` | Can push successfully without saving upstream tracking |
| `git branch -m` | Can rename the branch before reporting a config-write failure |
| A checkout that would replace a protected tracked config file | Can report `unable to unlink old`, leave the old contents in place as a modified file, and still switch branches with exit status 0 |
| `rm -rf`, checkouts, and worktree cleanup touching anchored directories | Can fail after making partial changes, because anchored directories cannot be removed or renamed inside the session |

### Details and limits

- This is startup protection for discovered, existing files and directories.
  It is not a read-only policy for all Git metadata, for nested repositories
  that are not submodules under `.git/modules`, or for config files and
  submodules created during the session.
- With `extensions.worktreeConfig` enabled, a missing `config.worktree` in a
  directory the session can write is created empty on the host, so it can be
  protected. An empty file does not change what Git does.
- Each protected file, hooks directory, and otherwise unmounted parent
  directory adds a mount. Repositories with many worktrees, submodules, or
  deeply nested includes can need many mounts; on QEMU each directory mount is
  also a separate 9p device.
- The `worktree_metadata` option controls how linked-worktree gitdir and
  commondir mounts are made; see
  [Worktree metadata](mounts.md#worktree-metadata).

> [!WARNING]
> Config protection does not prevent host code execution through writable Git
> metadata. An agent can still create a previously absent `.git/commondir` to
> redirect Git to an unprotected config, which can affect later host Git
> commands. Use `--project-mount readonly`, without writable aliases, when Git
> metadata must not change; linked-worktree metadata also follows the
> read-only project mount, or use `--worktree-metadata readonly` for it alone.

### Review targets

`enclave review-target` reads the repository through a temporary Git
directory under Enclave's state directory, which sessions do not mount unless
`--allow-sensitive-mounts` is given. It stops with an error if that directory
would be inside the reviewed repository or cannot be created. The reviewed
work tree is the directory that holds the `.git` entry; `core.worktree` is
ignored.

- From Git config it reads only the repository format and checkout settings
  such as `core.filemode` and `core.autocrlf`: from your system and global
  config, the repository's config and, when `extensions.worktreeConfig` is
  enabled, the worktree's `config.worktree`, with the usual precedence.
  `GIT_CONFIG_GLOBAL`, `GIT_CONFIG_SYSTEM` and `GIT_CONFIG_NOSYSTEM` choose
  the system and global files as for your own Git, except that a relative
  path in `GIT_CONFIG_GLOBAL` or `GIT_CONFIG_SYSTEM` is always taken from the
  directory you run Enclave in; Git takes it from the top of the work tree
  when run in a subdirectory of one. It does not follow
  includes in any of these files, refuses repository extensions it does not
  know, and ignores other `GIT_*` variables.
- Its diffs never run filters, external diff, textconv or fsmonitor commands
  or hooks, do not write the repository's index, and skip changes inside
  submodule working trees.
- An uncommitted change to a file with a `filter` attribute, such as Git LFS
  or git-crypt, is listed with the status `filtered` and no diff, because its
  content could only be compared by running the filter. That holds for new,
  deleted and renamed files, and for files that were touched but not changed.
  An attribute that is unset (`-filter`) or unspecified (`!filter`) is no
  filter; a filter driver of any name, `unset` included, is.
  A file renamed between a path with a `filter` attribute and one without is
  listed under its new path, and the diff shows only the path without the
  attribute, as a new or deleted file, or paired by Git with another changed
  file as a rename.
- Missing objects of a partial clone are not fetched: the review stops with
  an error naming the missing object.
