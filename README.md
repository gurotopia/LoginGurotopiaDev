# GuroLogin

Single-binary Go rewrite of the Gurotopia login backend (`LoginGurotopia`).
It serves the login dashboard, GrowID login/registration validation and token
refresh endpoints against Gurotopia's MariaDB `peer` table — with no Node.js,
Bun, npm dependencies or Vercel requirement.

The compiled program is one self-contained executable with the HTML template
and favicon embedded.

## Quick start

From this folder (with a `Gurotopia/` folder next to it or in the parent):

```powershell
go run ./cmd/guro-login
# or build the binary
go build -trimpath -ldflags "-s -w" -o guro-login.exe ./cmd/guro-login
.\guro-login.exe
```

`guro-login` discovers `Gurotopia/mysql_login.txt` automatically, connects to
MariaDB and listens on `http://127.0.0.1:3000`.

Check it in a browser or with curl:

```powershell
curl http://127.0.0.1:3000/healthz
curl -X POST http://127.0.0.1:3000/player/login/dashboard -d ""
```

## Configuration

The database URL is resolved in this order (first match wins):

1. `--database-url` flag
2. `DATABASE_URL` environment variable
3. `DATABASE_URL` in `.env` in the working directory (then next to the binary)
4. `Gurotopia/mysql_login.txt` from the discovered Gurotopia folder
   (`--gurotopia-dir`, `GUROTOPIA_DIR`, or auto-discovery in `./Gurotopia`,
   `../Gurotopia`, next to the binary, etc.)

Accepted database URL formats:

```txt
mysql://root:password@127.0.0.1:3306/gurotopia
mariadb://root:password@127.0.0.1:3306/gurotopia
root:password@tcp(127.0.0.1:3306)/gurotopia
```

The schema name defaults to `gurotopia` (matching Gurotopia's
`include/database/database.cpp`); override it with `--database`.

If no database URL can be resolved, `guro-login` exits with a hint. A working
MariaDB connection is required at startup: the login endpoints verify
credentials and GrowID availability against Gurotopia's `peer` table.

### Flags

| Flag | Default | Description |
| --- | --- | --- |
| `--database-url` | | Database URL/DSN (see order above) |
| `--gurotopia-dir` | auto | Path to the Gurotopia project folder |
| `--database` | `gurotopia` | Override schema/database name |
| `--listen` | `127.0.0.1:3000` | Listen address |
| `--tls` | `false` | Serve HTTPS (auto-uses `Gurotopia/resources/ctx/server.crt` + `server.key` when no cert flags are given) |
| `--tls-cert`, `--tls-key` | | Custom TLS certificate and key |
| `--version` | | Print version and exit |

## Endpoints

Protocol-compatible with `LoginGurotopia/index.ts`:

- `GET /` → `Hello, world!`
- `GET /healthz` → `{"status":"ok"}`
- `GET /favicon.ico`
- `ALL /player/login/dashboard` → serves the dashboard with base64-encoded client data in `_token`
- `ALL /player/growid/login/validate`
  - registration when `email` is present (checks `growId`/password, password confirmation, and `GrowID` uniqueness in `peer`)
  - login otherwise (queries `peer.password`, applies 5-failures/1-hour per-IP lockout)
  - returns base64 tokens with `reg=1` (registration) or `reg=0` (login)
- `ALL /player/growid/checktoken` → `307` redirect to `/player/growid/validate/checktoken`
- `ALL /player/growid/validate/checktoken` → accepts JSON, urlencoded, single-key form payload or raw `text/plain` body; verifies the token against `peer`, refreshes `_token`, strips `&reg=0`

The web layer never inserts rows into `peer`; on first login with a `reg=1`
token Gurotopia's C++ server creates the account (starter items, etc.).

## Using with Gurotopia

The game client obtains `loginurl` from `Gurotopia/server_data.php`, so run
`guro-login` as a sidecar on the port named there (the client expects HTTPS):

1. Start `guro-login` on a port of your choice. The Growtopia client expects
   HTTPS for the login page, so enable TLS with Gurotopia's existing certs:

   ```powershell
   guro-login.exe --tls --listen 127.0.0.1:8443
   ```

2. Edit `Gurotopia/server_data.php`:

   ```txt
   loginurl|www.growtopia1.com:8443
   ```

   (Use whatever hostname your hosts file already maps to `127.0.0.1`.)

### Local certificate

`Gurotopia/resources/ctx/server.crt` is a self-signed local certificate
(`CN=*.growtopiagame.com`, CA:TRUE so every validator treats it as a trusted
root) with SANs for `www.growtopia1.com`, `www.growtopia2.com`,
`growtopia1.com`, `growtopia2.com`, `*.growtopiagame.com`,
`growtopiagame.com`, `localhost`, `127.0.0.1` and `::1`. Both Gurotopia's port
443 listener and GuroLogin use it, so the client must trust it; otherwise the
client aborts the handshake and GuroLogin logs `tls: unknown certificate`.

```powershell
certutil -user -addstore Root Gurotopia\resources\ctx\server.crt
```

Restart Gurotopia, GuroLogin and the game client after replacing the
certificate/key. On another Windows account or PC, import the certificate there
too. To revert to the original certificate files, use `git checkout --
resources/ctx/server.crt resources/ctx/server.key` inside `Gurotopia/`.

### Database requirements

- MariaDB running with the schema Gurotopia creates (`gurotopia`, table `peer`
  with at least `uid`, `growid`, `password`).
- Start Gurotopia once before `guro-login` so the database and tables exist;
  otherwise `guro-login` fails fast with a connection error.
- `mysql_login.txt` values map to `host`, `user`, `password`
  (optional `port`, `database`), then become a DSN.

## Versioning

The app version lives in `VERSION` (currently `0.2.1`) and is also the default
in `cmd/guro-login/main.go`. `make build`/`make all` inject the `VERSION` value
into the binary via `-X main.version=...`; `guro-login --version` prints it and
the server logs it at startup.

## CI and releases

`.github/workflows/release.yml` runs tests, builds and packages all targets on
pushes to `main`/`master`, `v*` tags and manual `workflow_dispatch` runs. Pull
requests run tests and builds only, without publishing.

On every non-PR run it creates or updates a GitHub Release:

- Release title: `GuroLogin v<version>` (for example `GuroLogin v0.2.1`)
- Tag: `v<version>`
- Assets (compressed; extract after download):
  - `guro-login-v<version>-windows-amd64.zip`
  - `guro-login-v<version>-linux-amd64.tar.xz`
  - `guro-login-v<version>-macos-amd64.tar.xz` (Intel Mac)
  - `guro-login-v<version>-macos-arm64.tar.xz` (Apple Silicon)

If the release for the current version already exists, the workflow updates its
title and replaces the archives. Bump `VERSION` to publish a new release. A push
to a `v*` tag must match `VERSION`.

Extract after download:

```powershell
Expand-Archive .\guro-login-v0.2.1-windows-amd64.zip -DestinationPath .
```

```bash
tar -xf guro-login-v0.2.1-linux-amd64.tar.xz
tar -xf guro-login-v0.2.1-macos-arm64.tar.xz
```

## Build & test

```bash
go test ./...
go vet ./...
make build        # bin/guro-login (bin/guro-login.exe on Windows)
make windows      # cross-compile bin/guro-login-windows-amd64.exe
make linux
make darwin
```

Requires Go (no CGO). `go-sql-driver/mysql` is the only non-stdlib runtime
dependency; it is pure Go, so cross-compilation works without a C toolchain.

Optional database integration test (read-only probes):

```powershell
$env:GUROLOGIN_TEST_DSN = "root:pass@tcp(127.0.0.1:3306)/gurotopia"
go test ./internal/database
```

## Behaviour notes / differences from LoginGurotopia

- Single static binary: template and favicon are embedded; no Node/Bun runtime.
- `{{ data }}` is replaced in **both** dashboard forms. The TypeScript version
  used `String.replace`, replacing only the login form and leaving the
  registration form's `_token` as a literal placeholder.
- Error messages injected into the HTML are HTML-escaped.
- Failed logins show only the generic
  `Account credentials missmatched.` message (plus the remaining attempt count
  for non-loopback clients), without revealing whether the GrowID exists or the
  password was wrong.
- Registration validates GrowID availability only (no email uniqueness check).
  A taken GrowID re-opens the dashboard on the registration form with the
  GrowID input cleared and a `GrowID is already taken` message.
- `checktoken` treats a `reg=1` token as a login token once Gurotopia has
  created the `peer` row (Gurotopia inserts it on the first game connection),
  so the client's follow-up token refresh no longer returns
  `GrowID is already taken`. A different account's password still gets that
  error.
- Per-IP lockout (5 failures → 1 hour) is kept for non-loopback clients, but is
  **not enforced for loopback** (`127.0.0.1`/`::1`). All local game/browser
  clients share the loopback address, so locking it would lock the local owner
  out of their own server for an hour.
- TLS connections log the received ClientHello SNI as
  `[TLS] ClientHello from <addr> sni="..." ...` to help diagnose certificate
  name/port mismatches.
- `res.send(JSON.stringify(...))` success responses (`login/validate` and
  `validate/checktoken`) use `Content-Type: text/html; charset=utf-8` like
  Express; error responses from `res.json(...)` keep
  `Content-Type: application/json; charset=utf-8`.
- Token contents, lockout thresholds (5 failures → 1 hour, non-loopback only),
  endpoint paths and success messages match the current
  `LoginGurotopia/index.ts`.
