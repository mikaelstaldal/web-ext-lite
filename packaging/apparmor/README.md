# AppArmor on Ubuntu

This enforcing profile confines the installed static CLI to `~/web-ext-lite/`, its own temporary directories,
and network access. Put extension sources, signing metadata, source archives,
artifacts, and writable development profiles under that workspace. It permits writes throughout the workspace;
it does not restrict network destinations. Other home files are not generally accessible.
Run from inside the workspace or supply explicit source and artifact paths.

## Install

Build with `./build.sh`, then run these commands on the Ubuntu host with AppArmor enabled:

```bash
mkdir -p ~/web-ext-lite
sudo install -m 0755 bin/web-ext-lite /usr/local/bin/web-ext-lite
sudo install -m 0644 packaging/apparmor/usr.local.bin.web-ext-lite /etc/apparmor.d/usr.local.bin.web-ext-lite
sudo apparmor_parser -Q -T /etc/apparmor.d/usr.local.bin.web-ext-lite
sudo apparmor_parser -r /etc/apparmor.d/usr.local.bin.web-ext-lite
sudo aa-status
```

The `-Q` command checks policy compilation without loading it. Automatic confinement applies only to the
installed path, not `go run .` or `bin/web-ext-lite`. Use `TMPDIR=/tmp` if your environment overrides it.

```bash
/usr/local/bin/web-ext-lite lint -s ~/web-ext-lite/my-extension
/usr/local/bin/web-ext-lite build -s ~/web-ext-lite/my-extension -a ~/web-ext-lite/artifacts
```

## Firefox and local adjustments

`run` supports a native Firefox executable only when an applicable Firefox AppArmor profile is already loaded.
The `Px` rules require that transition and scrub unsafe environment variables. The browser's own policy must
allow the extension and temporary profile paths, debugger connection, and receiving TERM/KILL from
`web-ext-lite`. Add this rule inside the browser profile (and any separate helper profiles that need it):

```text
signal (receive) set=(term kill) peer=web-ext-lite,
```

The supplied send rules cover `firefox` and its child profiles; adjust both policies for other helper labels.
Ubuntu's Snap launcher and Flatpak are not supported by this baseline. For `run`, explicitly select an installed native binary with
`--firefox /usr/lib/firefox/firefox`; the default Ubuntu `firefox` launcher usually selects Snap.
Other launchers require separately developed and validated transitions.

Add extra filesystem rules inside `/etc/apparmor.d/local/usr.local.bin.web-ext-lite`, for example:

```text
owner /srv/extensions/ r,
owner /srv/extensions/** r,
owner /srv/extension-artifacts/ rw,
owner /srv/extension-artifacts/** rwk,
```

Ensure those directories have suitable Unix ownership and permissions, then reload with `apparmor_parser -r`.
Custom `TMPDIR`, browser binaries, and writable profiles outside the workspace also need explicit rules.

Named-profile lookup and copying existing browser profiles are opt-in. Prefer a dedicated development profile
inside the workspace. To copy an existing profile, grant read access to its `profiles.ini` and only the selected
profile directory in the local include. Native roots include `~/.mozilla/firefox/` and
`~/.config/mozilla/firefox/`; a custom `XDG_CONFIG_HOME` needs its own path. Absolute profile paths also need
explicit rules. Granting access to a complete browser profile exposes its cookies and saved-login files to
the network-enabled CLI.

## Validate on the host

Exercise `lint`, `build`, `run` (including reload and Ctrl-C), and `sign` against an AMO test server or an
intended submission. Signing uploads data; it is not a read-only smoke test. Inspect denials with
`sudo journalctl -k -g 'apparmor="DENIED"'` and adjust the narrowest necessary rules.
Parser validation alone does not establish that all workflows work on a particular Ubuntu installation.

Policy references: [Ubuntu AppArmor guide](https://ubuntu.com/server/docs/how-to/security/apparmor/) and
[Ubuntu profile syntax](https://manpages.ubuntu.com/manpages/noble/man5/apparmor.d.5.html).
