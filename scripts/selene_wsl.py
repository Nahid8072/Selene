#!/usr/bin/env python3
"""WSL implementation of selene.ps1; systemd owns processes, never PID files."""
import fcntl
import base64
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import socket
import stat
import subprocess
import sys
import tempfile
import time
import urllib.parse
import urllib.request


class LauncherError(Exception):
    pass


def run(args, *, timeout=20, env=None, check=True):
    try:
        result = subprocess.run(args, text=True, capture_output=True, timeout=timeout, env=env)
    except (OSError, subprocess.TimeoutExpired):
        raise LauncherError('A required tool is missing or exceeded its deadline.') from None
    if check and result.returncode:
        raise LauncherError('A launcher command failed; use logs or check the documented prerequisites.')
    return result


def atomic(path, value, mode=0o600):
    fd, temp = tempfile.mkstemp(prefix='.launcher-', dir=path.parent)
    try:
        with os.fdopen(fd, 'w') as stream:
            os.fchmod(stream.fileno(), mode)
            stream.write(value)
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(temp, path)
        directory = os.open(path.parent, os.O_DIRECTORY)
        try:
            os.fsync(directory)
        finally:
            os.close(directory)
    finally:
        if os.path.exists(temp):
            os.unlink(temp)


def private_json(path):
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW)
    with os.fdopen(fd) as stream:
        info = os.fstat(stream.fileno())
        if not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid() or info.st_mode & 0o077:
            raise LauncherError('Launcher configuration and ownership records must be owned by the WSL user with mode 600.')
        return json.load(stream)


def native(path):
    result = run(['stat', '-f', '-c', '%T', str(path)]).stdout.strip()
    return result not in ('9p', 'drvfs', 'fuseblk', 'ntfs', 'smb2') and not str(path).startswith('/mnt/')


class Launcher:
    def __init__(self, request):
        self.request = request
        self.project = Path(request['project']).resolve(strict=True)
        if not all((self.project / name).is_file() for name in ('go.mod', 'package.json', 'vite.config.ts')):
            raise LauncherError('The project must contain the existing Go and Vite applications.')
        os.chdir(self.project)
        self.key = hashlib.sha256(str(self.project).encode()).hexdigest()[:16]
        self.state = Path(os.environ.get('XDG_STATE_HOME', str(Path.home() / '.local/state'))) / 'selene-launcher' / self.key
        self.state.mkdir(parents=True, exist_ok=True, mode=0o700)
        if self.state.is_symlink() or self.state.stat().st_uid != os.getuid() or self.state.stat().st_mode & 0o077 or not native(self.state.resolve()):
            raise LauncherError('Launcher state requires a private directory on the native Linux filesystem.')
        self.owner_path = self.state / 'owner.json'
        self.owner = private_json(self.owner_path) if self.owner_path.exists() else None
        self.cfg = None
        self.timeout = min(300, max(5, int(request.get('timeout', 60))))

    def unit(self, role):
        return f'selene-{self.key}-{role}.service'

    def anchor_held(self):
        with open(self.state / 'session.lock', 'a') as lock:
            try:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                return False
            except BlockingIOError:
                return True

    def hold(self):
        # This is a WSL client lifetime anchor, not a process supervisor. It
        # starts/stops nothing and uses a kernel lock to prevent duplicates.
        with open(self.state / 'session.lock', 'a') as lock:
            try:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                return
            if not self.owner:
                return
            cookie = self.owner['cookie']
            while private_json(self.owner_path).get('cookie') == cookie:
                if not any(self.inspect(role) in ('active', 'activating') for role in ('backend', 'frontend')):
                    return
                time.sleep(0.5)

    def inspect(self, role):
        props = run(['systemctl', '--user', 'show', self.unit(role), '--no-pager',
                     '-p', 'LoadState', '-p', 'ActiveState', '-p', 'Description', '-p', 'InvocationID'], check=False)
        values = dict(line.split('=', 1) for line in props.stdout.splitlines() if '=' in line)
        if values.get('LoadState', 'not-found') == 'not-found':
            return 'stopped'
        expected = f'Selene launcher {self.key} {self.owner["cookie"]} {role}' if self.owner else None
        if values.get('Description') != expected:
            raise LauncherError('A service name is occupied by an unrecognized unit. It will not be adopted or stopped.')
        return values.get('ActiveState', 'unknown')

    def load_config(self, path=None):
        path = path or Path(self.request['config']).expanduser()
        if not path.is_absolute() or not path.exists():
            raise LauncherError('Create the private WSL launcher.json configuration described in the Windows setup guide.')
        cfg = private_json(path)
        allowed = {'data_dir', 'database_url', 'http_port', 'frontend_port', 'postgres_cluster', 'go_binary', 'node_binary', 'npm_cli'}
        if not isinstance(cfg, dict) or set(cfg) - allowed:
            raise LauncherError('Unknown launcher configuration field.')
        for value in cfg.values():
            if isinstance(value, str) and any(c in value for c in '\r\n\0'):
                raise LauncherError('Configuration values must not contain control characters.')
        for key, default in [('http_port', 8080), ('frontend_port', 5173)]:
            cfg.setdefault(key, default)
            if type(cfg[key]) is not int or not 1024 <= cfg[key] <= 65535:
                raise LauncherError('Service ports must be integers from 1024 to 65535.')
        if cfg['http_port'] == cfg['frontend_port']:
            raise LauncherError('Backend and frontend ports must differ.')
        if not cfg.get('data_dir') or not Path(cfg['data_dir']).is_absolute():
            raise LauncherError('SELENE_DATA_DIR must be an existing absolute Linux directory.')
        data = Path(cfg['data_dir']).resolve(strict=True)
        if not data.is_dir() or not native(data) or not os.access(data, os.R_OK | os.W_OK | os.X_OK):
            raise LauncherError('SELENE_DATA_DIR must be writable on the native Linux filesystem, not a Windows mount.')
        cfg['data_dir'] = str(data)
        url = urllib.parse.urlsplit(cfg.get('database_url', ''))
        if url.scheme not in ('postgres', 'postgresql') or url.hostname not in ('127.0.0.1', 'localhost') or not url.path.strip('/') or not url.username:
            raise LauncherError('Configure the existing PostgreSQL database URL with a loopback host, user, and database.')
        options = urllib.parse.parse_qs(url.query)
        if url.fragment or set(options) - {'sslmode', 'connect_timeout', 'application_name'}:
            raise LauncherError('Database URL options must not override the validated host, port, user, or database.')
        self.pgport = url.port or 5432
        self.pgenv = dict((key, value) for key, value in os.environ.items() if not key.startswith('PG'))
        self.pgenv.update(PGHOST='127.0.0.1', PGPORT=str(self.pgport),
                          PGUSER=urllib.parse.unquote(url.username), PGDATABASE=urllib.parse.unquote(url.path[1:]), PGCONNECT_TIMEOUT='3')
        if 'sslmode' in options:
            self.pgenv['PGSSLMODE'] = options['sslmode'][0]
        if url.password is not None:
            self.pgenv['PGPASSWORD'] = urllib.parse.unquote(url.password)
        cfg['database_url'] = urllib.parse.urlunsplit(url._replace(netloc=url.netloc.replace('@localhost', '@127.0.0.1')))
        self.cfg = cfg
        return cfg

    def database(self, start=False):
        clusters = json.loads(run(['pg_lsclusters', '--json']).stdout)
        matches = [c for c in clusters if int(c['port']) == self.pgport]
        configured = self.cfg.get('postgres_cluster')
        if configured:
            if not re.fullmatch(r'16/[a-zA-Z0-9_-]+', configured):
                raise LauncherError('postgres_cluster must identify an existing PostgreSQL 16 cluster.')
            matches = [c for c in matches if f'{c["version"]}/{c["cluster"]}' == configured]
            if len(matches) != 1:
                raise LauncherError('The configured cluster does not match the database port; no cluster was started.')
        cluster = matches[0] if len(matches) == 1 else None
        if len(matches) > 1 or cluster and str(cluster['version']) != '16':
            raise LauncherError('The database port does not uniquely identify PostgreSQL 16.')
        if start and cluster and not cluster.get('running'):
            if not configured:
                raise LauncherError('PostgreSQL is down. Explicitly configure postgres_cluster before automatic startup.')
            unit = f'postgresql@16-{cluster["cluster"]}.service'
            result = run(['sudo', '-n', 'systemctl', 'start', unit], check=False, timeout=30)
            if result.returncode:
                raise LauncherError('PostgreSQL needs administrator startup. Start the configured cluster in WSL, then retry; no second cluster is created.')
        ready = run(['pg_isready', '-q', '-h', '127.0.0.1', '-p', str(self.pgport), '-t', '3'], check=False).returncode == 0
        query = run(['psql', '-X', '-w', '-Atqc', 'SHOW server_version_num'], env=self.pgenv, check=False)
        authenticated = query.returncode == 0 and query.stdout.strip().isdigit() and int(query.stdout.strip()) // 10000 == 16
        label = f'16/{cluster["cluster"]}' if cluster else 'external PostgreSQL'
        if start and not (ready and authenticated):
            raise LauncherError('PostgreSQL 16 is unavailable or the configured database credentials failed. No application services were started.')
        return f'{label} port {self.pgport}: {"accepting" if ready else "unavailable"}', authenticated

    def status(self):
        backend, frontend = self.inspect('backend'), self.inspect('frontend')
        if self.cfg is None:
            snapshot = self.state / 'session.json'
            try:
                self.load_config(snapshot if self.owner and snapshot.exists() and 'active' in (backend, frontend) else None)
            except (LauncherError, OSError, ValueError):
                clusters = json.loads(run(['pg_lsclusters', '--json']).stdout)
                return dict(ok=True, wsl='running (Ubuntu 24.04 / WSL2 / systemd)', backend=backend, frontend=frontend,
                            postgres='; '.join(f'{c["version"]}/{c["cluster"]} port {c["port"]}: {"online" if c.get("running") else "down"}' for c in clusters),
                            database_ready=False, note='Application configuration is missing or invalid; see the Windows setup guide.')
        pg, authenticated = self.database()
        return dict(ok=True, wsl='running (Ubuntu 24.04 / WSL2 / systemd)', postgres=pg,
                    database_ready=authenticated and self.probe(self.cfg['http_port'], '/readyz', 'ready'),
                    backend=backend, frontend=frontend, session_anchor=self.anchor_held(),
                    backend_url=f'http://127.0.0.1:{self.cfg["http_port"]}', frontend_url=f'http://127.0.0.1:{self.cfg["frontend_port"]}',
                    note='PostgreSQL and persistent application data are never stopped or removed by stop.')

    @staticmethod
    def probe(port, path, expected=None):
        try:
            with urllib.request.urlopen(f'http://127.0.0.1:{port}{path}', timeout=1) as response:
                data = response.read(65536)
                if expected:
                    return json.loads(data).get('status') == expected
                return response.status == 200 and b'/@vite/client' in data
        except (OSError, ValueError):
            return False

    def wait(self, role):
        deadline = time.monotonic() + self.timeout
        port = self.cfg['http_port' if role == 'backend' else 'frontend_port']
        while time.monotonic() < deadline:
            state = self.inspect(role)
            if state in ('failed', 'stopped', 'inactive'):
                break
            if role == 'backend':
                ready = self.probe(port, '/healthz', 'up') and self.probe(port, '/readyz', 'ready')
            else:
                ready = self.probe(port, '/')
            if state == 'active' and ready:
                return
            time.sleep(0.2)
        raise LauncherError(f'{role.capitalize()} failed readiness. Use logs; services started by this attempt were stopped.')

    def stop_roles(self, roles):
        # Validate all unit ownership before making any changes.
        states = {role: self.inspect(role) for role in roles}
        for role in ('frontend', 'backend'):
            if role in states and states[role] != 'stopped':
                run(['systemctl', '--user', 'stop', self.unit(role)], timeout=20)
                run(['systemctl', '--user', 'reset-failed', self.unit(role)], check=False)

    def tools(self):
        root = Path.home() / '.local/share/selene-launcher/toolchain/node_modules'
        go = self.cfg.get('go_binary') or shutil.which('go') or '/usr/local/go/bin/go'
        installed = next((p for p in (root / 'node/bin/node', root / 'node-linux-x64/bin/node') if p.is_file()), None)
        node = self.cfg.get('node_binary') or (str(installed) if installed else shutil.which('node'))
        npm = self.cfg.get('npm_cli') or str(root / 'npm/bin/npm-cli.js')
        if not node or not Path(node).is_file() or not Path(npm).is_file():
            raise LauncherError('Install Linux Node 22.12+ and npm, or configure node_binary and npm_cli. Windows Node is not used.')
        version = run([node, '--version']).stdout.strip().lstrip('v').split('.')
        if len(version) < 2 or int(version[0]) < 22 or int(version[0]) == 22 and int(version[1]) < 12:
            raise LauncherError('Linux Node 22.12 or newer is required.')
        self.toolenv = dict(os.environ, PATH=f'{Path(node).parent}:{Path(go).parent}:/usr/local/bin:/usr/bin:/bin', PYTHONDONTWRITEBYTECODE='1')
        return go, node, npm

    def prepare_frontend(self, node, npm):
        view = self.state / 'frontend'
        view.mkdir(exist_ok=True, mode=0o700)
        package, lock = self.project / 'package.json', self.project / 'package-lock.json'
        fingerprint = hashlib.sha256(package.read_bytes() + lock.read_bytes()).hexdigest()
        stamp = view / '.dependencies'
        if not stamp.exists() or stamp.read_text() != fingerprint or not (view / 'node_modules/vite/bin/vite.js').is_file():
            shutil.copyfile(package, view / 'package.json')
            shutil.copyfile(lock, view / 'package-lock.json')
            result = run([node, npm, 'ci', '--prefix', str(view), '--no-audit', '--no-fund'], env=self.toolenv, timeout=300, check=False)
            if result.returncode:
                raise LauncherError('Linux frontend dependency installation failed. Check network access and npm prerequisites; Windows dependencies were not changed.')
            atomic(stamp, fingerprint)
        for name in ('src', 'public', 'index.html'):
            source, target = self.project / name, view / name
            if source.exists() and not target.exists():
                target.symlink_to(source, target_is_directory=source.is_dir())
        shutil.copyfile(self.project / 'vite.config.ts', view / 'vite.config.ts')
        config = ('import original from "./vite.config.ts";\nimport { mergeConfig } from "vite";\n'
                  'export default mergeConfig(original, ' + json.dumps({
                      'root': str(view), 'resolve': {'preserveSymlinks': True},
                      'server': {'host': '127.0.0.1', 'port': self.cfg['frontend_port'], 'strictPort': True,
                                 'proxy': {p: f'http://127.0.0.1:{self.cfg["http_port"]}' for p in ('/api', '/healthz', '/readyz')}}}) + ');\n')
        atomic(view / 'launcher.config.ts', config)
        return [node, str(view / 'node_modules/vite/bin/vite.js'), '--config', str(view / 'launcher.config.ts')]

    def start_unit(self, role, command):
        env = {'PATH': self.toolenv['PATH'], 'PYTHONDONTWRITEBYTECODE': '1'}
        if role == 'backend':
            env.update(SELENE_DATABASE_URL=self.cfg['database_url'], SELENE_DATA_DIR=self.cfg['data_dir'],
                       SELENE_HTTP_ADDR=f'127.0.0.1:{self.cfg["http_port"]}', SELENE_MODULE_ROOT=str(self.project))
        def quote(value):
            return '"' + value.replace('\\', '\\\\').replace('"', '\\"') + '"'
        envfile = self.state / f'{role}.env'
        atomic(envfile, ''.join(f'{key}={quote(value)}\n' for key, value in env.items()))
        run(['systemd-run', '--user', '--quiet', '--unit', self.unit(role),
             '--description', f'Selene launcher {self.key} {self.owner["cookie"]} {role}',
             '--property', f'WorkingDirectory={self.project}', '--property', f'EnvironmentFile={envfile}',
             '--property', 'KillMode=control-group', '--property', 'TimeoutStopSec=10s',
             '--property', 'Restart=no', '--property', 'UMask=0077', '--', *command])

    def start(self):
        self.load_config()
        states = {role: self.inspect(role) for role in ('backend', 'frontend')}
        fingerprint = hashlib.sha256(json.dumps(self.cfg, sort_keys=True).encode()).hexdigest()
        if any(s in ('active', 'activating', 'deactivating') for s in states.values()):
            if self.owner['config_hash'] != fingerprint:
                raise LauncherError('Services are already running with another configuration. Stop them before changing configuration.')
        for role, state in states.items():
            if state == 'active':
                continue
            port = self.cfg['http_port' if role == 'backend' else 'frontend_port']
            with socket.socket() as sock:
                # Match server bind semantics: closed connections in TIME_WAIT
                # do not indicate a live listener after a normal restart.
                sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
                try:
                    sock.bind(('127.0.0.1', port))
                except OSError:
                    raise LauncherError(f'Port {port} is occupied; its existing process will not be stopped.') from None
        self.database(start=True)
        if states['backend'] == states['frontend'] == 'active':
            self.wait('backend'); self.wait('frontend')
            return dict(self.status(), started=[], cookie=self.owner['cookie'])
        go, node, npm = self.tools()
        frontend = self.prepare_frontend(node, npm) if states['frontend'] != 'active' else None
        binary = self.state / 'selene'
        if states['backend'] != 'active':
            result = run([go, 'build', '-o', str(binary) + '.new', './cmd/selene'], env=self.toolenv, timeout=180, check=False)
            if result.returncode:
                raise LauncherError('Backend build failed; no new application services were started.')
            os.replace(str(binary) + '.new', binary)
        if not any(s == 'active' for s in states.values()):
            self.stop_roles(['frontend', 'backend'])
            self.owner = {'cookie': secrets.token_hex(32), 'config_hash': fingerprint}
            atomic(self.owner_path, json.dumps(self.owner))
            states = dict.fromkeys(states, 'stopped')
        atomic(self.state / 'session.json', json.dumps(self.cfg))
        started = []
        try:
            for role, command in [('backend', [str(binary)]), ('frontend', frontend)]:
                if states[role] != 'active':
                    if states[role] != 'stopped':
                        self.stop_roles([role])
                    started.append(role)
                    self.start_unit(role, command)
                self.wait(role)
            return dict(self.status(), started=started, cookie=self.owner['cookie'])
        except Exception:
            self.stop_roles(started)
            raise

    def logs(self):
        snapshot = self.state / 'session.json'
        if snapshot.exists():
            self.cfg = private_json(snapshot)
        elif self.cfg is None:
            try:
                self.load_config()
            except (LauncherError, OSError, ValueError):
                self.cfg = {}
        parts = []
        for role in ('backend', 'frontend'):
            self.inspect(role)
            output = run(['journalctl', '--user', '-u', self.unit(role), '-n', '50', '--no-pager', '-o', 'cat'], check=False).stdout
            parts.append(f'--- {role} ---\n' + output)
        output = '\n'.join(parts)
        url = urllib.parse.urlsplit(self.cfg.get('database_url', ''))
        for secret in [self.cfg.get('database_url'), url.password, urllib.parse.unquote(url.password or ''), self.owner['cookie'] if self.owner else None]:
            if secret:
                output = output.replace(secret, '[REDACTED]')
        output = re.sub(r'(?i)(postgres(?:ql)?://|https?://)[^\s/@]+:[^\s/@]+@', r'\1[REDACTED]@', output)
        output = re.sub(r'(?i)((?:token|cookie|password|authorization)[\w-]*\s*[=:]\s*)\S+', r'\1[REDACTED]', output)
        output = re.sub(r'\b[0-9a-fA-F]{32,64}\b', '[REDACTED]', output)
        output = re.sub(r'(?im)(authorization\s*[:=]).*$', r'\1 [REDACTED]', output)
        output = re.sub(r'(?<![:/\w])/(?:[^\s:/]+/)*[^\s:]*', '[PATH]', output)
        return dict(ok=True, logs=output)


def main():
    request = json.load(sys.stdin)
    release = dict(line.strip().split('=', 1) for line in Path('/etc/os-release').read_text().splitlines() if '=' in line)
    if release.get('ID', '').strip('"') != 'ubuntu' or release.get('VERSION_ID', '').strip('"') != '24.04' or 'microsoft-standard' not in os.uname().release.lower():
        raise LauncherError('This launcher requires Ubuntu 24.04 on WSL2.')
    if Path('/proc/1/comm').read_text().strip() != 'systemd' or run(['systemctl', '--user', 'show-environment'], check=False).returncode:
        raise LauncherError('Enable systemd in WSL and ensure the user systemd manager is available; see the setup guide.')
    launcher = Launcher(request)
    with open(launcher.state / 'command.lock', 'a') as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            raise LauncherError('Another launcher command is in progress. Retry after it finishes.') from None
        action = request['action']
        if action == 'anchor':
            reply = dict(ok=True, held=launcher.anchor_held())
        elif action == 'start':
            reply = launcher.start()
        elif action == 'status':
            reply = launcher.status()
        elif action in ('stop', 'rollback'):
            roles = ['frontend', 'backend']
            if action == 'rollback':
                rollback = request['rollback']
                if not launcher.owner or rollback['cookie'] != launcher.owner['cookie'] or not set(rollback['roles']) <= set(roles):
                    raise LauncherError('Startup ownership changed; rollback was refused.')
                roles = rollback['roles']
            launcher.stop_roles(roles)
            deadline = time.monotonic() + 3
            while launcher.anchor_held() and time.monotonic() < deadline:
                if any(launcher.inspect(role) == 'active' for role in ('backend', 'frontend')):
                    break
                time.sleep(0.1)
            reply = dict(ok=True, wsl='running', backend=launcher.inspect('backend'), frontend=launcher.inspect('frontend'),
                         postgres='preserved (not stopped)', database_ready=None, note='Application data and PostgreSQL were preserved.')
        elif action == 'logs':
            reply = launcher.logs()
        else:
            raise LauncherError('Unknown launcher command.')
    print(json.dumps(reply))


if __name__ == '__main__':
    try:
        if len(sys.argv) == 3 and sys.argv[1] == '--hold':
            project = base64.b64decode(sys.argv[2], validate=True).decode()
            Launcher({'project': project}).hold()
        else:
            main()
    except LauncherError as error:
        print(json.dumps({'ok': False, 'error': str(error)})); sys.exit(1)
    except Exception:
        print(json.dumps({'ok': False, 'error': 'Launcher configuration or runtime state is invalid. No unrecognized service was stopped.'})); sys.exit(1)
