# web-ext-lite

A small replacement for Mozilla's [web-ext](https://github.com/mozilla/web-ext), for developing Firefox
WebExtensions. It runs, lints, packages and signs extensions for Firefox desktop, and is a single static binary
with no dependencies outside the Go standard library, so there is no npm dependency tree to trust.

It aims to be a drop-in replacement for the common uses of web-ext: the commands and options below have the same
names and meaning. Chromium, Firefox for Android, configuration files and listing-only AMO features are left out.

## Building

```bash
./build.sh        # gofmt check, tests, lint, then a static binary in bin/web-ext-lite
GOOS=darwin GOARCH=arm64 ./build.sh   # cross-compile
```

Only Go is needed. The binary is built with `CGO_ENABLED=0`, so it is statically linked.

The tests use fakes for Firefox and addons.mozilla.org. To also run an extension in a real Firefox:

```bash
WEB_EXT_LITE_TEST_FIREFOX=/usr/bin/firefox go test -run TestRealFirefox .
```

## AppArmor on Ubuntu

See [the AppArmor guide](packaging/apparmor/README.md) for a CLI confinement profile and installation instructions.

## Commands

Every option can also be given in an environment variable: `WEB_EXT_` followed by the long option name in upper
case with `-` as `_`, such as `WEB_EXT_SOURCE_DIR` or `WEB_EXT_API_SECRET`. Options given on the command line
win. Options that take a list are repeated: `-i a -i b`. `web-ext-lite <command> --help` lists all options.

Common options: `-s, --source-dir` (default `.`), `-a, --artifacts-dir` (default `./web-ext-artifacts`),
`-i, --ignore-files GLOB` and `-v, --verbose`.

Globs are relative to the source directory and support `*`, `?`, `[...]`, `**` and braces (`*.{pem,key}`). As in
web-ext, wildcards do not match a leading dot. Negation (`!x`) and extglobs (`@(a|b)`) are rejected rather than
silently misread.

### run

```bash
web-ext-lite run -s dist
MOZ_HEADLESS=1 web-ext-lite run -s build/test --no-input --no-reload
```

Starts Firefox with a new temporary profile, installs the extension as a temporary add-on through the Firefox
remote debugging protocol, and reloads it when its files change or when you type `r` and Enter. It ends when
Firefox is closed, and stops Firefox on Ctrl-C or SIGTERM. The temporary profile is then removed.

- `-f, --firefox BINARY`: a path, a command on `$PATH`, or `flatpak:org.mozilla.firefox`.
- `-p, --firefox-profile PROFILE`: a profile directory or name to copy; with `--keep-profile-changes` it is used
  directly (never a default profile), and `--profile-create-if-missing` creates it.
- `--pref NAME=VALUE`, `-u, --start-url URL`, `--arg ARG`, `--devtools`, `--browser-console`.
- `--no-reload`, `--no-input`, `--watch-file FILE`, `--watch-ignored GLOB`.

Firefox's own output is shown with `--verbose`. Changes are found by polling every half second.

With the Snap package of Firefox (Ubuntu's default), the temporary profile is made in `~/snap/firefox/common`,
since the Snap has its own `/tmp`. The Snap cannot read hidden directories in your home directory, so keep the
extension elsewhere.

### build

```bash
web-ext-lite build -s dist --overwrite-dest
```

Packages the extension as `{name}-{version}.zip` in the artifacts directory (`-n, --filename` changes the
template; any manifest key can be used, and a localized name is resolved). Hidden files, `node_modules`, `.zip`
and `.xpi` files and the artifacts directory are left out. Entries are sorted and have a fixed timestamp, so the
same files always give the same package.

### lint

```bash
web-ext-lite lint -s dist [--output json] [--warnings-as-errors] [--self-hosted]
```

Checks for what Firefox or addons.mozilla.org would reject or warn about, and exits with 1 on errors:

- the manifest: required keys, `manifest_version`, the version format AMO accepts, the add-on id,
  `strict_min_version`, `data_collection_permissions`, unknown keys, Manifest V2/V3 mix-ups, permissions,
  host match patterns, background scripts (Firefox has no background service worker), and the content security
  policy;
- that every file the manifest refers to is in the package;
- locales: `default_locale`, valid `messages.json` files, and that every `__MSG_name__` exists;
- the code: `eval` and the like, `innerHTML` and other HTML injection, remote and inline scripts in HTML, and
  flagged file types.

This is a subset of Mozilla's addons-linter, which checks the manifest against Firefox's full schemas and parses
the JavaScript. AMO runs addons-linter on every upload, so `sign` reports anything this misses.

### sign

```bash
WEB_EXT_API_KEY=... WEB_EXT_API_SECRET=... web-ext-lite sign -s dist --channel unlisted
```

Packages the extension, uploads it to addons.mozilla.org with the
[v5 API](https://mozilla.github.io/addons-server/topics/api/addons.html), waits for validation, submits the
version, and downloads the signed `.xpi` into the artifacts directory once it is approved. The manifest must
have an add-on id.

- `--api-key-file FILE` and `--api-secret-file FILE`: read plain-text credentials from separate files,
  trimming surrounding whitespace. CLI credentials override environment credentials; within the same source,
  file options take precedence.
  They can also be set with `WEB_EXT_API_KEY_FILE` and `WEB_EXT_API_SECRET_FILE`.
- `--api-credentials-file FILE`: read the API key from the first line and the API secret from the second.
  Accepts LF or CRLF and an optional final newline; both lines must be non-empty.
  Also available as `WEB_EXT_API_CREDENTIALS_FILE`. CLI credentials override environment credentials;
  within the same source, the combined file takes precedence over separate files and direct values.
- `--channel listed|unlisted` (required).
- `--timeout MS` for validation (default 15 minutes) and `--approval-timeout MS` for signing (default the same;
  `0` submits without waiting).
- `--amo-metadata FILE`: JSON merged into the submission, for listing details of a new listed add-on.
- `--upload-source-code FILE`: an archive of the source code, for bundled or minified code.
- `--amo-base-url URL` (for AMO's test servers) and `--api-proxy URL`.

The upload and the version submitted from it are remembered in `.amo-upload-uuid` in the source directory (with
the API URL and a hash of the API key, never the key itself). Signing the same files again, for example after an
approval timeout or `--approval-timeout 0`, resumes waiting for that version instead of uploading or submitting
again.

## How it works

- `run` writes the preferences web-ext uses into `user.js` (they enable the remote debugger and turn off
  updates, telemetry and first-run pages), starts `firefox -start-debugger-server <port> -foreground -no-remote
  -profile <dir>` in its own process group, connects to the debugger on `127.0.0.1`, and sends
  `installTemporaryAddon` to the add-ons actor. Packets are `<length>:<json>` over TCP.
- `sign` authenticates with a JWT signed with HMAC-SHA256, valid for five minutes, sent only to the API host.

## License

Copyright 2026 Mikael Ståldal.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.

