# OMAI

OMAI is a per-user, CLI-first manager for Linux AppImages. It validates and
imports images without running them, keeps a flat command-name-based store,
and creates user-owned desktop launchers. It does not need root privileges.
It installs no daemon, service, timer, telemetry, or automatic update check.

## Install

Install the latest release binary in `~/.local/bin`; the command uses `curl`
or `wget`, whichever is available:

```sh
arch=$(case "$(uname -m)" in x86_64|amd64) echo amd64;; aarch64|arm64) echo arm64;; *) echo "Unsupported architecture" >&2; exit 1;; esac) && url="https://github.com/ipmanlk/omai/releases/latest/download/omai-linux-${arch}" && mkdir -p "$HOME/.local/bin" && if command -v curl >/dev/null 2>&1; then curl -fL "$url" -o "$HOME/.local/bin/omai"; elif command -v wget >/dev/null 2>&1; then wget "$url" -O "$HOME/.local/bin/omai"; else echo "Install curl or wget, then try again." >&2; exit 1; fi && chmod +x "$HOME/.local/bin/omai"
```

Make sure `~/.local/bin` is on your `PATH`, then run `omai --help`. For
checksum and signature verification, see [Release verification](#release-verification).

## Supported systems

- Linux on `amd64` and `arm64`
- AppImage Type 1 and Type 2
- Bash, zsh, and fish shell PATH snippets

OMAI does not emulate other CPU architectures. It can manage an image for a
different architecture, but cannot launch it on the current host.
Type 1 images use ISO 9660 and Type 2 images use SquashFS; OMAI supports both
for inspection, import, and local launch.

## Install and build

Download the Linux binary for your architecture from the repository's
[GitHub Releases page](../../releases/latest).
Release assets include a SHA-256 manifest and a keyless Sigstore bundle for
that manifest.

To build from source, use Go 1.27.1 or newer:

```sh
go test ./...
go build -trimpath -o omai ./cmd/omai
```

The Makefile wraps the common development and release tasks:

```sh
make build              # local ./omai binary
make test               # full test suite
make check              # gofmt check, vet, and tests
make release-current    # dist/omai-<current-goos>-<current-goarch>
make release            # dist/omai-linux-amd64, omai-linux-arm64, SHA256SUMS
```

## Quick start

```sh
omai install ./Editor.AppImage
omai list
omai info org.example.Editor
omai open ./Another.AppImage
```

By default, installation moves an image into
`${XDG_DATA_HOME:-$HOME/.local/share}/appimages` only after its managed payload,
manifest, and requested launchers have been committed. The payload is stored
under a safe shell command name; the stable application ID is recorded
separately in `.metadata/`. Use `--copy` to keep the source file:

```sh
omai install --copy --command editor ./Editor.AppImage
```

`omai open FILE` inspects an unmanaged image, then offers **Install and run**,
**Run once** (the default), and **Cancel**. Run once launches the supplied file
without registering or relocating it. If it is not executable, OMAI adds only
owner-execute permission for the launch and restores the original permissions
if execution fails. End-of-input cancels. Already-managed payloads launch
directly without a prompt.

For scripts, choose explicitly:

```sh
omai open --run-once ./Editor.AppImage
omai open --install-and-run --copy ./Editor.AppImage
```

An unmanaged image opened without an explicit action needs an interactive
terminal; OMAI never guesses a choice in non-interactive use. `omai install`
imports an image but does not launch it.
If an image has no reliable embedded application identity, choose a stable ID
when first importing it and reuse that ID for later local replacements:

```sh
omai install --id org.example.CustomEditor ./CustomEditor.AppImage
omai install --replace --id org.example.CustomEditor ./CustomEditor-new.AppImage
```

## Commands

```text
omai install [OPTIONS] FILE
omai open [--install-and-run|--run-once] [OPTIONS] FILE
omai list [--json]
omai info NAME
omai check-updates [--json] [NAME...]
omai update [--yes] [--json] NAME | --all
omai remove [--yes] NAME
omai relink [--copy|--move] NAME FILE
omai repair [NAME]
omai rename NAME --command NEW_COMMAND
omai init bash|zsh|fish
omai open-handler enable|disable
omai config init|show|set KEY VALUE
```

Every command that selects a managed app accepts its stable ID, command name,
or display name. Matching ignores case, separators, accents, and `.AppImage`
suffixes, and recognizes individual words and common acronyms: `writer` finds
LibreOffice Writer, `vsc` finds Visual Studio Code, and `vcl` is treated as a
likely typo for VLC. Close misspellings are recognized too: in a terminal OMAI
shows its best match and asks you to confirm it (default **No**). If several
apps match similarly, or in non-interactive use, it prints the candidates and
exits with an error instead of guessing. Scripts should pass an exact ID or
command name.

Installation options include `--copy`, `--move`, `--replace`, `--id ID`,
`--command NAME`, `--menu-entry`, `--no-menu-entry`, `--desktop-shortcut`,
`--no-desktop-shortcut`, and `--force-integration`. A replacement with a
different image under an existing ID asks for confirmation in a terminal;
non-interactive use requires `--replace`.

`remove` also asks before deleting a managed app. `--yes` is the explicit
non-interactive consent for removal and updates. Modified or non-regular
payloads are left in place during removal and reported; unowned desktop files
and icons are likewise never overwritten or deleted.

## Shell commands and desktop integration

To add all managed AppImages to your shell PATH, add the printed snippet to
your shell startup file, for example:

```sh
eval "$(omai init bash)"
```

`omai init` prints a snippet; it never edits startup files. OMAI checks for
existing command names before creating or renaming a payload.

Menu entries and Desktop-folder shortcuts are enabled by default. They can be
controlled independently per app:

```sh
omai install --no-desktop-shortcut ./Editor.AppImage
omai config set desktop.desktopShortcut false
omai repair
```

Global `desktop.menuEntry` and `desktop.desktopShortcut` settings suppress or
restore their respective launchers while preserving per-app opt-outs.
`desktop.respectAppImageOptOut` defaults to true; `--force-integration` is an
explicit per-app override.

The optional file-manager integration is separate from normal app launchers.
It registers an opt-in, per-user, terminal-backed handler:

```sh
omai open-handler enable
omai open-handler disable
```

The handler only edits the user's XDG MIME defaults. A file manager must honor
the desktop entry's `Terminal=true` setting for interactive prompts. OMAI
never changes system MIME configuration, installs `binfmt_misc`, or intercepts
direct execution from a shell.

## Configuration and storage

Configuration is optional JSON at
`${XDG_CONFIG_HOME:-$HOME/.config}/omai/config.json`. Start with
`omai config init`, inspect effective settings with `omai config show`, and
change validated settings with `omai config set KEY VALUE`. Missing
configuration uses defaults; malformed or unsupported configuration is
reported rather than overwritten.

OMAI follows absolute XDG base-directory overrides. Relative overrides are
ignored with a warning and replaced by their standard per-user defaults.
Managed payloads live in the flat `appimages` directory under XDG data; manifests
and transaction state live in its hidden `.metadata` and `.staging`
subdirectories.

If the managed store or a Run once source is on a filesystem mounted with
`noexec`, OMAI refuses to launch it and explains how to move the image or
managed store to an executable per-user filesystem. Imports check available
space before staging; they do not silently move applications into system
directories.

## Updates and trust

Network access occurs only when the user explicitly runs `check-updates` or
`update`. OMAI supports embedded `zsync|https://...` update information and
requires HTTPS for control files, targets, and redirects. The zsync
implementation uses memory for matching and reconstruction, so both the
installed seed and replacement image must be at most 512 MiB. Larger images
remain manageable and can be replaced from a local file:

```sh
omai install --replace ./Editor-new.AppImage
```

For an available remote update, `omai update ID` checks first, then asks before
downloading and applying it. Use `omai update --yes ID` only when scripting
that consent.

Zsync block checks and its whole-file SHA-1 detect transfer errors; they do
**not** prove publisher identity. OMAI reports this limitation and does not
treat embedded update metadata as a signature. Verify an application's
publisher and distribution channel independently.

OMAI's format and metadata inspection does not execute the AppImage runtime or
payload. Launching an AppImage runs native code with the user's privileges.
Created launchers belong to the user; desktop environments may apply their own
trust prompts or executable-file policies.

## Release verification

Releases publish `omai-linux-amd64`, `omai-linux-arm64`, `SHA256SUMS`, and a
Sigstore bundle for the checksum manifest. Verify the manifest signature with
the identity of this repository's release workflow:

```sh
cosign verify-blob \
  --certificate-identity-regexp 'https://github.com/ipmanlk/omai/.github/workflows/release.yml@refs/tags/v.*' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --bundle SHA256SUMS.sigstore.json \
  SHA256SUMS
sha256sum --check SHA256SUMS
```

## License

OMAI is distributed under the MIT License. See [LICENSE](LICENSE).
