# Installing and using the cpami CLI

`cpami` is a single static binary. It reads every agent account through the
CLIProxyAPI gateway and tells you which account to use now. A client machine needs
three things: the binary, your gateway's URL, and the gateway's management key.
There is no default gateway, so every machine sets it once.

## 1. Install

### macOS (Apple silicon and Intel)

```sh
brew install antimatter-studios/tap/cpami
cpami --version
```

Upgrade with `brew upgrade cpami`. The tap checks each release's checksums and
build-provenance attestation before Homebrew is pointed at it.

### Linux

With Homebrew on Linux, the same command works:

```sh
brew install antimatter-studios/tap/cpami
```

Without Homebrew, download the archive for your CPU (`amd64` or `arm64`), check it,
and put the binary on your `PATH`:

```sh
version=0.1.2
arch=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
base=https://github.com/antimatter-studios/cpami/releases/download/v$version
curl -fsSLO "$base/cpami_${version}_linux_${arch}.tar.gz"
curl -fsSLO "$base/checksums.txt"
sha256sum --ignore-missing -c checksums.txt
tar xzf "cpami_${version}_linux_${arch}.tar.gz" cpami
sudo install -m 0755 cpami /usr/local/bin/cpami
cpami --version
```

### Windows

Download `cpami_<version>_windows_amd64.zip` (or `_arm64`) from the
[releases page](https://github.com/antimatter-studios/cpami/releases), then in
PowerShell:

```powershell
$version = "0.1.2"
$base = "https://github.com/antimatter-studios/cpami/releases/download/v$version"
Invoke-WebRequest "$base/cpami_${version}_windows_amd64.zip" -OutFile cpami.zip
Expand-Archive cpami.zip -DestinationPath "$env:LOCALAPPDATA\cpami" -Force
# Put it on your PATH for future shells:
[Environment]::SetEnvironmentVariable("Path", "$env:Path;$env:LOCALAPPDATA\cpami", "User")
& "$env:LOCALAPPDATA\cpami\cpami.exe" --version
```

### Checking a download's provenance (optional)

Every archive is attested by this repository's release workflow:

```sh
gh attestation verify cpami_0.1.2_darwin_arm64.tar.gz --repo antimatter-studios/cpami
```

## 2. Configure

There are three settings. On a workstation you set the first two; the third only
matters on a machine that runs the dashboard.

| Key | Environment variable | Default | What it is |
|---|---|---|---|
| `gateway-url` | `CPAMI_GATEWAY_URL` | none; required | the URL of the CLIProxyAPI gateway cpami reads |
| `management-key` | `CPAMI_MANAGEMENT_KEY` | none; required | the gateway's management secret (64 hex characters); the only secret |
| `dashboard-url` | `CPAMI_DASHBOARD_URL` | `http://127.0.0.1:8099` | where `cpami serve` runs the dashboard; it listens on this URL's host and port |

A setting comes from the first of these that has it: the command-line flag, the
environment, the config file, the built-in default.

### Using the config file (recommended for a workstation)

The file is `~/.config/cpami/config.json` on macOS and Linux (or
`$XDG_CONFIG_HOME/cpami/config.json`), and `%USERPROFILE%\.config\cpami\config.json`
on Windows. `cpami config path` prints where it is on this machine.

Set the gateway with `cpami config set`:

```sh
cpami config set gateway-url https://your-gateway.example
```

Do **not** pass the management key to `config set`: anything on a command line
can be seen in the process list. Put it in the file with an editor instead. The
file is plain JSON:

```json
{
  "gateway-url": "https://your-gateway.example",
  "management-key": "paste-the-64-hex-key-here"
}
```

On macOS and Linux, keep the file private:

```sh
mkdir -p ~/.config/cpami && chmod 700 ~/.config/cpami
"${EDITOR:-nano}" ~/.config/cpami/config.json
chmod 600 ~/.config/cpami/config.json
```

On Windows:

```powershell
New-Item -ItemType Directory -Force "$env:USERPROFILE\.config\cpami" | Out-Null
notepad "$env:USERPROFILE\.config\cpami\config.json"
```

Check what cpami sees. `cpami config get` (or `cpami config set`) with no key
lists every setting with its value or default and what it is for, and marks one
the environment overrides. The key
shows as its first four characters and then stars; only `config list --reveal`
prints it whole:

```sh
cpami config get
```

### Using the environment (for servers, CI and containers)

```sh
export CPAMI_GATEWAY_URL=https://your-gateway.example   # macOS / Linux
export CPAMI_MANAGEMENT_KEY=...
```

```powershell
$env:CPAMI_GATEWAY_URL = "https://your-gateway.example"   # Windows, this session only
$env:CPAMI_MANAGEMENT_KEY = "..."
```

The environment always wins over the file, so a deployment that sets only
variables behaves the same everywhere.

### Check it works

```sh
cpami health        # "ok", or the gateway's error and exit 1
cpami next --lines  # the account to use now, with what it has left
```

## 3. Commands

| Command | What it does |
|---|---|
| `cpami next` | prints the id of the account to use now, for example `claude:someone@example.com` |
| `cpami next --type claude` | the same, only Claude accounts (`codex`, `opencode`, `openrouter`, `openscale` also work) |
| `cpami next --lines` | one line: id, status, what is left, and why it is not usable if it is not |
| `cpami next --json` | the whole account as JSON |
| `cpami next --account <id>` | that account, whatever the ranking says, so you can see its state |
| `cpami account list` | every account as `{as_of, accounts[]}` JSON; add `--usable`, `--type NAME` or `--provider NAME` to filter |
| `cpami account quota <id>` | one account; exit 1 if the id is unknown |
| `cpami health` | checks the management key against the gateway |
| `cpami serve` | runs the dashboard and HTTP API at `dashboard-url` (default `http://127.0.0.1:8099`) |
| `cpami config path\|list\|get\|set\|unset` | reads and writes the config file |
| `cpami --version` | prints `cpami <version> (<commit>, <build date>)` |

`pick` is another name for `next`. Global options: `--gateway-url/-g URL`,
`--dashboard-url/-d URL` (serve), `--config-file/-c PATH`, `--quiet/-q`, `--help/-h`.

### Exit codes

| Code | Meaning |
|---|---|
| 0 | it worked |
| 1 | a failure, for example the gateway refused the key or could not be reached |
| 2 | a usage error, for example an unknown option or config key |
| 3 | `next` found no usable account; stdout is empty and stderr says why for each one |

Because `next` prints nothing on exit 3, it is safe in a script:

```sh
account=$(cpami next --type claude) || echo "no Claude account has quota left"
```

## 4. Running the dashboard on a machine

`cpami serve` starts the web dashboard and the HTTP API. Every request except
`/healthz` needs `Authorization: Bearer <management key>`. A read from the same
machine (loopback) is let through without it, so on your own machine you can open
<http://localhost:8099> in a browser. See the README's HTTP and Deploy sections for
the API and for running it in the cluster.
