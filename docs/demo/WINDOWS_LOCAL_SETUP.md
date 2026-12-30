# Selene from Windows PowerShell

Run these commands from the repository in Windows PowerShell 5.1 or newer:

```powershell
.\scripts\selene.ps1 start
.\scripts\selene.ps1 status
.\scripts\selene.ps1 logs
.\scripts\selene.ps1 open
.\scripts\selene.ps1 stop
```

`start` waits for backend health, database readiness, Vite, and Windows localhost
connectivity before opening the browser. Use `start -NoBrowser` to suppress that
last step. Repeating `start` keeps healthy services; `stop` is idempotent.
`open` checks readiness before opening the running frontend.

## One-time prerequisites

- Windows 11 with **Ubuntu 24.04 on WSL2**; the default distribution name is
  `Ubuntu-24.04`. Override it with `-Distribution` on each command if necessary.
- Systemd enabled in Ubuntu, with an available user manager. Check from Windows:

  ```powershell
  wsl --list --verbose
  wsl -d Ubuntu-24.04 --exec cat /etc/wsl.conf
  wsl -d Ubuntu-24.04 --exec systemctl --user is-system-running
  wsl -d Ubuntu-24.04 --exec pg_lsclusters
  ```

  `/etc/wsl.conf` needs `[boot]` with `systemd=true`. Enabling it can require a
  deliberate WSL restart; the launcher never shuts down WSL itself. For services
  to survive the last WSL login session, the owner may enable user lingering once
  with `loginctl enable-linger` in WSL. Services are started on demand, not at boot.
- The project's Go toolchain, Python 3, Git, PostgreSQL **16** client/cluster tools,
  Linux Node **22.12+**, and npm. Windows Node cannot run the Linux services.
  The launcher accepts explicit `go_binary`, `node_binary`, and `npm_cli` paths.
  It also recognizes the optional private Node/npm toolchain under
  `~/.local/share/selene-launcher/toolchain/node_modules/`.
- An existing application database and credentials. The launcher does not create
  roles, databases, clusters, or synthetic application records.
- An existing writable application data directory on the native Linux filesystem.
  Reuse the correct directory; do not point a production database at test data.

Inspection on this machine found systemd available, PostgreSQL `16/main` online
on **5432**, and only the default `postgres` database/role. The historical benchmark
files remain under the existing Linux data directory. A historical runbook's
5433 example is not discovery evidence. Supply the intended application database
or restore its backup before launching against that preserved data.

## Private configuration

Create `~/.config/selene/launcher.json` **inside Ubuntu**, owned by the WSL user
with permissions `600` (the parent should be `700`). A Windows command can open
the one-time editor without maintaining a WSL terminal:

```powershell
wsl -d Ubuntu-24.04 --cd ~ --exec mkdir -p -m 700 .config/selene
wsl -d Ubuntu-24.04 --cd ~ --exec nano .config/selene/launcher.json
wsl -d Ubuntu-24.04 --cd ~ --exec chmod 600 .config/selene/launcher.json
```

Example JSON — replace all placeholder values with the existing configuration:

```json
{
  "data_dir": "/absolute/linux/path/to/existing/selene-data",
  "database_url": "postgres://USER:URL_ENCODED_PASSWORD@127.0.0.1:PORT/DATABASE?sslmode=disable",
  "postgres_cluster": "16/main",
  "http_port": 8080,
  "frontend_port": 5173
}
```

Never commit this file or put credentials on a command line. An alternative
private Linux file can be selected with `-Config /absolute/linux/config.json`.
Ports remain loopback-only. Optional tool overrides are absolute Linux paths:
`go_binary`, `node_binary`, and `npm_cli` (npm's `bin/npm-cli.js`).

The launcher discovers clusters and verifies the URL's port, an authenticated
connection, and server major version. It can start a stopped cluster only when
`postgres_cluster` explicitly matches the installed PostgreSQL 16 cluster and
port, and noninteractive `sudo systemctl start postgresql@16-NAME.service` is
already authorized. Otherwise it stops with an explanation. Start that exact
cluster with the owner's normal administrator approval, then retry. It never
starts a second cluster and never stops PostgreSQL.

## Storage and service ownership

Repositories, mirrors, workspaces, benchmark runtime records, and the five D32
artifacts remain under the configured Linux data directory. Windows does not
delete or edit that data. The backend's existing migrations and startup recovery
still run before its listener becomes ready.

The launcher creates private state under
`~/.local/state/selene-launcher/<project-id>/` (or native-Linux `XDG_STATE_HOME`).
This holds a compiled backend, private environment/configuration snapshots, and
an isolated Linux frontend dependency directory. The first start runs `npm ci`
there; subsequent starts reuse it until the package files change. The Windows
dependency tree, package files, and frontend source remain unchanged. Source
files are linked into the Linux Vite view; its generated configuration preserves
symlinks, binds loopback, and forwards API requests to the configured backend port.

Systemd user units `selene-<project-id>-backend.service` and
`selene-<project-id>-frontend.service` own their entire process cgroups. A private
ownership record is checked against the unit identity before stop or reuse.
Numeric PIDs are never accepted as proof of ownership. Unknown unit-name or port
collisions fail safely. `stop` targets only recognized Selene units.

A hidden Windows `wsl.exe` session remains open while recognized Selene units
are active. A kernel lock permits only one such session per checkout; it exits
after stop and never signals processes. This is needed because
[systemd services alone do not keep WSL alive](https://learn.microsoft.com/windows/wsl/systemd).
Windows logoff, reboot, or an explicit WSL shutdown still ends the session;
run `start` again afterward.

## Failures and recovery

1. Run `status`, then `logs`. Logs contain recent real journal output with
   credentials, capability values, and absolute paths redacted.
2. Resolve missing tools, database authentication, invalid data paths, or port
   conflicts. Do not kill unrelated processes to clear a port; choose another
   configured port or stop that application's service yourself.
3. Run `stop`, update configuration if needed, then `start`. Configuration changes
   do not silently replace running services. A failed start stops only services
   created by that attempt and preserves already-running services and data.
4. If backend startup reports reconciliation failure, address the existing
   recovery condition; do not delete benchmark identities to bypass it.
5. If WSL is stopped, `status`/`stop` do not boot it. `start` boots the configured
   distribution. Windows localhost forwarding/firewall issues fail readiness
   and roll back newly started services.

`-TimeoutSeconds 120` extends each readiness wait; build/dependency installation
have separate bounded deadlines. `-Json` provides machine-readable status.

## Verification

With launcher services stopped, run from Windows:

```powershell
.\scripts\tests\launcher_integration.ps1 -OpenBrowser -PreservedData '~/selene-smoke-data'
```

This creates its own disposable PostgreSQL 16 cluster and data directory, tests
the actual PowerShell commands and failures, checks preserved data read-only,
then removes only its fixture. The database checksum check uses the local
`postgres` OS account through WSL. Omit `-OpenBrowser` for unattended testing.
Adjust `-PreservedData` to the existing Linux data directory. The test refuses to
replace already-running launcher services. No benchmark run is started.
