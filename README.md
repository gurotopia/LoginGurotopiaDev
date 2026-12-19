<h1 align="center">GuroLogin</h1>

<p align="center">
  <strong>Single-binary Go login server for Gurotopia</strong>
</p>

<p align="center">
  <a href="https://github.com/Gurotopia/LoginGurotopiaDev/releases"><img src="https://img.shields.io/github/v/release/Gurotopia/LoginGurotopiaDev?style=flat-square&label=release" alt="Release"></a>
  <a href="VERSION"><img src="https://img.shields.io/badge/version-0.2.1-blue?style=flat-square" alt="Version"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-green?style=flat-square" alt="License"></a>
</p>

## What is GuroLogin?

GuroLogin is a lightweight, self-contained rewrite of Gurotopia's login backend
(`LoginGurotopia`). It serves the Growtopia login dashboard and handles GrowID
login, registration, and token validation against Gurotopia's MariaDB `peer`
table.

- One static binary with the dashboard template and favicon embedded.
- No Node.js, Bun, npm, or Vercel required.
- Pure Go, cross-compiled for Windows, Linux, and macOS.

## How to use it

### 1. Download and extract

Download the archive for your platform from the
[Releases](https://github.com/Gurotopia/LoginGurotopiaDev/releases) page:

| Platform | Archive |
| --- | --- |
| Windows (amd64) | `guro-login-v0.2.1-windows-amd64.zip` |
| Linux (amd64) | `guro-login-v0.2.1-linux-amd64.tar.xz` |
| macOS (Intel) | `guro-login-v0.2.1-macos-amd64.tar.xz` |
| macOS (Apple Silicon) | `guro-login-v0.2.1-macos-arm64.tar.xz` |

```powershell
Expand-Archive .\guro-login-v0.2.1-windows-amd64.zip -DestinationPath .
```

```bash
tar -xf guro-login-v0.2.1-linux-amd64.tar.xz
```

### 2. Start GuroLogin

```powershell
guro-login.exe --tls --listen 127.0.0.1:8443
```

GuroLogin automatically discovers the sibling `Gurotopia` folder and uses
`Gurotopia/mysql_login.txt` plus the certificate in `Gurotopia/resources/ctx/`.
Start Gurotopia once beforehand so the `gurotopia` database and `peer` table
exist.

### 3. Point Gurotopia to it

Set the `loginurl` line in `Gurotopia/server_data.php` to the GuroLogin address:

```txt
loginurl|www.growtopia1.com:8443
```

Make sure the hostname resolves to `127.0.0.1` in your hosts file. Gurotopia
keeps serving `server_data.php` on port 443; GuroLogin serves the login page and
API on port 8443.

### Local certificate

Both servers use the local certificate at
`Gurotopia/resources/ctx/server.crt`. Trust it once per Windows account/PC:

```powershell
certutil -user -addstore Root Gurotopia\resources\ctx\server.crt
```

Fully restart the Growtopia client afterwards. If the certificate is replaced,
import the new `server.crt` again.

## Setup & documentation

### Build from source

Requires [Go](https://go.dev/). No C compiler or CGO is needed.

```bash
go test ./...
go vet ./...
make build
```

The version is stored in `VERSION` and injected into builds via
`-X main.version=<version>`. `--version` prints `guro-login <version>`.

Pushing to `main`/`master`, pushing a `v*` tag, or manually running the
`Build and Release` workflow runs the tests, builds all platform binaries, and
publishes a release named `GuroLogin v<version>` with compressed archives.
Bump `VERSION` to publish a new release.

### Flags

| Flag | Default | Description |
| --- | --- | --- |
| `--database-url` | auto | MySQL/MariaDB URL or DSN (overrides the resolution order below) |
| `--gurotopia-dir` | auto | Path to the Gurotopia project folder |
| `--database` | `gurotopia` | Override the database/schema name |
| `--listen` | `127.0.0.1:3000` | Address to listen on |
| `--tls` | `false` | Serve HTTPS (uses `--tls-cert`/`--tls-key`, or Gurotopia's `resources/ctx` certificate/key when omitted) |
| `--tls-cert` | | Custom TLS certificate file |
| `--tls-key` | | Custom TLS private key file |
| `--version` | | Print the version and exit |

Database configuration is resolved in this order:

1. `--database-url`
2. `DATABASE_URL` environment variable
3. `DATABASE_URL` in `.env` (working directory, then binary directory)
4. `Gurotopia/mysql_login.txt`

### Endpoints

| Endpoint | Purpose |
| --- | --- |
| `GET /` | Plain `Hello, world!` response |
| `GET /healthz` | Health check (`{"status":"ok"}`) |
| `GET /favicon.ico` | Embedded favicon |
| `ALL /player/login/dashboard` | Serves the login/registration page |
| `ALL /player/growid/login/validate` | Validates login or registration and issues a token |
| `ALL /player/growid/checktoken` | Redirects to `/player/growid/validate/checktoken` |
| `ALL /player/growid/validate/checktoken` | Verifies and refreshes a token |

### Notes

- Login failures show a generic `Account credentials missmatched.` message and
  do not reveal whether the GrowID exists or the password was wrong.
- Registration checks GrowID availability only; a taken GrowID reopens the
  registration form with the GrowID input cleared.
- Five failed login attempts from a non-loopback IP lock that IP for one hour.
  Loopback (`127.0.0.1` / `::1`) lockout is disabled so local clients are not
  locked out.
- Request logs do not include passwords or token contents.

## License

MIT — see [LICENSE](LICENSE). Copyright (c) 2026 Yoru Akio.

## Acknowledgements

- Built for the [Gurotopia](https://github.com/Gurotopia/Gurotopia) project.
- Go rewrite of [LoginGurotopia](https://github.com/Gurotopia/login-gurotopia).
- Database driver: [go-sql-driver/mysql](https://github.com/go-sql-driver/mysql).
