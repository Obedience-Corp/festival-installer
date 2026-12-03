# Automatic setup and repair

`festival setup integrations` is the common app/CLI setup operation. It caches
camp/fest/Obey-generated helpers, adds one owned startup block, verifies a fresh
shell, and installs current user provider hooks. Shell startup uses local files
and performs no installer network check. `festival setup` without a subcommand
still creates the starter camp.

The JSON envelope's `data.schema` is `festival-integrations/v1`. Its fields are
`shell`, `ready`, `changed`, `new_terminal`, `disabled`, and `checks`. Each check
has an `id`, `status`, `message`, optional `path`, and `repairable`. In JSON mode, exit success
means a report was produced; callers must inspect readiness. Without `--json`,
not-ready reports exit nonzero, including root refusal and a persisted opt-out.
An explicit `--disable` exits successfully when removal and persistence succeed. `upgrade_required`
means the resolved tool cannot generate its integration, so the app can update
it and retry. Read-only `--check` does not write installer state, startup files,
or hooks, but fresh-shell verification executes the user's startup scripts.

## Customization and removal

Bash setup covers `.bashrc` and the first existing login profile. Zsh honors
`ZDOTDIR`, Fish honors `XDG_CONFIG_HOME`, and PowerShell uses its resolved
profile. Detection retains the absolute login-shell executable, including a
Homebrew shell outside the GUI's PATH. On Windows, automatic setup configures
and probes both installed PowerShell editions independently, even when a
Git Bash launch provides a POSIX `SHELL`; PowerShell 7 and Windows PowerShell 5
use different profiles. Missing shell executables are
reported separately from startup/helper failures. An explicit `--shell`
(name or absolute executable path) overrides detection. Unsupported
shells and malformed/duplicate Festival blocks are reported for repair.
Existing aliases and functions are never edited; see "Provider commands" below
for how a typed `claude`, `codex` or `grok` is still started under obey. The
probe never launches a provider.

PowerShell's owned block is limited to console prompt
sessions: script, command, encoded-command and ordinary piped invocations do
not load helpers or change PATH. Other PowerShell hosts/custom launch modes
are left alone and may require explicit integration. Automatic setup intentionally
does not change the Windows user Path registry: the managed bin directory is
available in configured interactive PowerShell prompts, but is not added to
`cmd.exe`, Explorer launches, or scripts. Use explicit executable paths there,
or choose the separate advanced PATH setup if process-wide discovery is wanted.
Zsh keeps its usual completion security prompt in ordinary terminals; only the
bounded readiness child skips insecure completion directories without prompting.

Changes preserve unrelated bytes and permissions, follow rc symlinks, and save
backups under `$FESTIVAL_HOME/backups/integration` (default home:
`~/.obey/installer`). Setup uses the installer lock and rejects concurrent file
changes before replacement. Backups are written atomically and checked on
retry, including recovery from an incomplete earlier backup. Repeated setup is
idempotent. Root/sudo invocations skip all integration and provider-hook work
and return a repairable not-ready report; run setup as the normal user.

`--disable` removes tracked owned startup blocks and persists the preference.
Provider-hook repair is independent: a hook warning does not fail a completed
opt-out.
`--enable` restores automatic configuration. `install --no-shell-setup` records
the same opt-out. Provider hooks remain useful for observation and explicit
wrapped launches. Uninstall refreshes the helper for remaining components and
removes owned blocks when none remain. Receipt-owned Obey uninstall first removes
its user-scoped provider hooks, then its service, while the binary still exists.
Root/sudo Obey uninstall refuses before cleanup or binary deletion; rerun as the
normal user so the hooks and binary are removed under the same identity.
A cleanup failure is reported with a retry path; binary removal still follows
the existing uninstall warning contract. Installs without receipts are left alone. Cached helper files, preferences, and
backups are retained; unrelated configuration is never removed.

## One-time wrap notice

When a person's own `claude`, `codex` or `grok` function or alias is wrapped by a
provider shim, the report lists the names in `newly_wrapped`. Those names are derived
from `$FESTIVAL_HOME/shim-state.json` on every report, `--check` included, and are
empty when automatic integration is disabled or the state file cannot be used.

A startup file whose Festival provider line a repair wrote or moved is different: the
repair records it in `shim-state.json` under `pending_reordered` (every file it wrote,
on every exit after the write that can still reach the state file, including a late
error and a cancelled run). It stays there until it is
told. A report lists it in `newly_reordered` unless a `provider_wrapper` check for the
shell it belongs to is `timed_out`, `failed` or `shadowed` (the file is then not yet
verified): a steady `absolute_path`, `unclassified` or `not_installed` provider says
nothing about line order and does not hold the notice back. A file that is pending but
not listable stays pending and is listed by the first later report that verifies it,
wherever the move was made (`festival update`, the app's setup step, a `--json` run).
The state write uses its own short bound and survives cancellation; if it still fails,
`reorder_only` is false. A file already told
is never recorded again, so a provider installer re-run that moves the line a second
time stays silent. `--keep-path-order` and `--disable` remove
the files whose line they take out from `pending_reordered`, and never touch what was
already told. When `shim-state.json` cannot be used, nothing is recorded or listed. A pending file whose
startup file no longer holds Festival's provider line (a release without this change can
remove it) is not listed, and the next writing repair drops it; `--check` only skips it.

`reorder_only` is true when a repair's only change was writing or moving Festival's
provider PATH line and every file it wrote is either already told or recorded as
pending by that run. It is false when the move could not be recorded.

`festival setup wrap-notice ack --provider claude --file /path/.zshrc --json` records
the names as told, under the installer lock (a file moves from `pending_reordered` to
`notified_reordered`; a file that is not pending when the ack runs inside the lock, for
example after `--keep-path-order`, is ignored and gets no text), and returns
`acknowledged`, `reordered`, `disabled` and `notice` for exactly the names it newly
recorded. Festival App calls it and shows the notice.
`festival setup integrations`, `festival install` and `festival update` call it only
when stdin, stdout and stderr are all terminals, without `--json`, and with `CI` unset;
`festival setup integrations --check` and every other command do not. Opting out never
clears what was told.

## Provider commands

With an obey that has `obey wrap shims`, the repair asks obey to write three
small launchers (shims) for `claude`, `codex` and `grok` into
`<FESTIVAL_HOME>/shims` and puts that directory first on PATH in the shell
helper, so a typed provider name, or your own alias or function that ends by
running it, starts under obey. Scripts, pipes and non-interactive runs pass
straight through to the provider.

The repair then starts your shell (bash twice: as a login and as a non-login
shell) and asks what each name resolves to, without running it. Each provider
gets one `provider_wrapper` check:

- `ready`: the shim runs first. `wrapped_custom`: your own alias or function
  runs the provider name as a command, so it reaches the shim.
- `absolute_path`: your definition runs a path or another command directly,
  so Festival cannot wrap it; `obey wrap <name>` still works.
- `reordered`: a later PATH line put another directory first, so the repair
  wrote a separate block at the end of the startup file, between
  `# >>> festival provider shims >>>` and `# <<< festival provider shims <<<`.
  The message names the file and line number, never the line's text.
- `shadowed`: something still runs first (a login file or hook that runs
  later, or you removed the block or chose to keep your PATH order).
- `not_installed`, `unclassified` (a definition longer than 64 KiB, or one
  that names the provider but not as a command Festival recognises; it does
  not make the report not ready), and `shims_unavailable` (this obey cannot
  write shims, or the install path holds a character the shims cannot carry,
  such as an apostrophe; Festival keeps its shell functions).

Festival reads your alias or function as text and never runs it. It reports
`wrapped_custom` only when one command in it runs the bare name: at the start
of the definition or after `;`, `&&`, `||`, a line break, `{`, or a keyword
such as `then`, `do`, `else` (fish `and`, `or`, `not`, `begin`), optionally
after `VAR=value`, `command`, `exec`, `env`, or zsh `noglob`/`nocorrect`;
quoted (`"claude"`) or escaped (`\claude`) names count. The shim wraps only
when the terminal is on stdin, stdout and stderr, so a provider command in a
pipeline, with a redirection, run in the background, inside `$(...)`,
backticks, fish `(...)` or a subshell does not count. Nor does the name as an
argument (`echo claude is disabled`, `open -a claude`), inside a quoted
string, in a comment, after `command -v`, `builtin`, `sudo` or a `PATH=`
prefix, or in a case pattern. Any of those, a here-document or an unclosed
quote in the definition gives `unclassified`. A definition that never names
the provider is `absolute_path`.

`festival setup integrations --keep-path-order` removes the provider block at
the end of your startup files and stops Festival adding it again. It does not
take the shims off PATH: Festival's helper still puts them first where the
helper runs, so a provider stays wrapped unless a PATH line of yours that runs
later puts another directory ahead of them, which is then reported `shadowed`.
`--disable` removes everything Festival added, including the shims. If you delete the provider block by hand, Festival records that and
does not add it again until `festival setup integrations --enable`. These
choices live in `<FESTIVAL_HOME>/shim-state.json`.

The probe starts your real shell as an interactive shell, so system startup
files also run (macOS `/etc/zshrc`, `/etc/zprofile`, `/etc/bashrc`,
`/etc/profile`; Linux `/etc/zsh/*`, `/etc/bash.bashrc`; fish
`/etc/fish/config.fish`, `vendor_conf.d` and `conf.d`) and can change what a
typed name resolves to. System files that run before your own startup file
are overridden by Festival's helper or its provider block; one that runs after
it (such as `/etc/zlogin`) can still put another directory first, which is
reported `shadowed` and which the repair cannot change.

A file named `<startup file>.bak.<number>` next to `.zshrc` is made by Grok's
installer on its first edit (it also adds zsh `fpath` and `compinit` lines to
its block). Festival does not create it; Festival's own backups are under
`<FESTIVAL_HOME>/backups/integration`.

Limits: a hook that changes PATH only when a prompt is drawn is not seen by the
probe; `absolute_path` and `wrapped_custom` are read from the definition's
text, never run; zsh is probed as a login shell, which is what macOS
terminals start.

## App-managed toolchains and prerequisites

The global `--managed` flag selects a separate installer-managed toolchain for
status, resolve, install, update, and integration setup. The app passes it on
every installer invocation. When a package-owned copy is incompatible, a signed
managed copy is installed in the user installer bin directory; no Homebrew,
AUR, or other package files are overwritten. Reported tool paths show the copy
in use. Generated shell helpers put those tool directories first. CLI calls
without this explicit mode retain existing package ownership rules.

`festival setup prerequisites --json` installs missing Git using the OS:
macOS developer tools, Windows Git.Git through winget, or a supported Linux
package manager through desktop pkexec authorization. Festival never captures
an administrator password. Linux requires pkexec and apt-get, dnf, pacman, or
zypper; Windows requires winget. Offline, denied authorization, or unavailable
system installers produce a retryable explanation. macOS installation can be
pending while the system dialog runs. Status checks query `xcode-select -p`
before executing Apple's Git launcher, so missing developer tools do not raise
an installation dialog from a read-only status check. The JSON command returns
a report even when Git is unavailable; callers inspect `ready` and `pending`.
The human command exits nonzero until Git is ready, including while the macOS
developer-tools installer is pending. Some Windows environments need the app
reopened after Git installation to inherit the new PATH.

## Releases

Ship the installer API before an app that requires it. App packaging verifies
the staged installer's schema and managed-mode support in addition to release
checksums. Obey must contain `wrap shell-init` and compatible provider hooks.
Obey is proprietary and is installed from distributed artifacts, never by
requiring customer access to its private source repository.

The desktop app can set `FESTIVAL_APP_TOOL_BIN` to its existing absolute private
launcher directory. Helpers keep that directory first after adding tool parents,
so a stale executable beside another selected tool cannot shadow the app's exact
resolved executables. Empty, relative, or missing directories are ignored.
Ordinary terminals without this launch environment retain normal managed PATH
ordering. The app owns the directory and keeps it alive for its terminal sessions.
