# noctis

A proxy client for the terminal: it stores share links and subscriptions, runs a server through a proxy core, and
points a command, the shell, the machine's proxy settings or the whole machine at it.

This archive holds three programs. Keep them in one directory: `noctis` finds `sing-box` and `noctis-broker` beside
itself.

- `noctis`: the command-line tool and its terminal interface.
- `noctis-broker`: the privileged component that mode 3 needs. `noctis service install` installs it as a system
  service; nothing runs it otherwise.
- `sing-box`: the proxy core.

Some servers need another core. xhttp and mKCP run only on `xray`; ShadowsocksR, Snell, Mieru, AmneziaWG and OpenVPN
run only on `mihomo`, and OpenVPN needs mihomo 1.19.28 or newer. `noctis` looks for `xray` and `mihomo` beside itself,
in the browser helper's install directory, then on `PATH`; `XRAY_BIN` and `MIHOMO_BIN` point at a binary elsewhere.
`noctis doctor` lists the cores it found.

## Install

The installer downloads the latest release, checks it against the release's `SHA256SUMS`, puts the three programs
into one directory and adds that directory to your `PATH`. Run it again to update.

```sh
curl -fsSL https://noctis.c0nn3ct.info/cli.sh | bash            # macOS, Linux: ~/.noctis/bin
```

```powershell
irm https://noctis.c0nn3ct.info/cli.ps1 | iex                   # Windows: %LOCALAPPDATA%\Programs\noctis
```

By hand: unpack the archive and put the directory on your `PATH`, or copy all of its files into one directory that is
on it. On Linux and Windows the archive also carries the cronet library that NaïveProxy servers need; keep it next to
`sing-box`. To check that an archive was built by the release workflow of this repository:
`gh attestation verify <archive> -R c0nn3ct-info/noctis`.

The binaries are not signed yet. The installer is not affected; on macOS, a copy downloaded with a browser carries
the quarantine flag and is refused at the first run. Clear the flag on the unpacked directory:

```sh
xattr -dr com.apple.quarantine <directory>
```

On Windows, SmartScreen may warn about an unknown publisher, and the UAC prompt for `noctis service install` names
`noctis-broker.exe` with an unknown publisher.

## Use

```sh
noctis add 'vless://…'          # store a server; `noctis subs add <url>` for a subscription
noctis add - < server.ovpn      # a server from a file: OpenVPN .ovpn or WireGuard .conf
noctis ls                       # the stored servers
noctis up                       # mode 0: a local proxy listener, Ctrl+C stops it
noctis run -- curl https://example.com   # mode 1: one command through the proxy
noctis up --system 2            # mode 2: the machine's proxy settings point at the session
noctis service install          # once, as an administrator: the component mode 3 needs
noctis up --system 3            # mode 3: the whole machine through a TUN
noctis ui                       # the terminal interface
noctis doctor                   # what this machine can run, and why not
```

`noctis --help` lists every command, and `noctis <command> --help` shows a command's options.
`noctis service uninstall` removes the privileged component again.
