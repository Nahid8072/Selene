"""Disposable fixtures for the Windows interface tests; never application data."""
import hashlib
import json
import os
from pathlib import Path
import shutil
import socket
import subprocess
import sys
import tempfile

PG = '/usr/lib/postgresql/16/bin/'


def command(args):
    return subprocess.run(args, capture_output=True, text=True, check=True, timeout=30).stdout.strip()


def fingerprint(root):
    digest = hashlib.sha256()
    if root.exists():
        for path in sorted(root.rglob('*')):
            digest.update(str(path.relative_to(root)).encode())
            if path.is_symlink():
                digest.update(os.readlink(path).encode())
            elif path.is_file():
                with path.open('rb') as stream:
                    for block in iter(lambda: stream.read(1024 * 1024), b''):
                        digest.update(block)
    return digest.hexdigest()


def main(req):
    action = req['action']
    if action == 'database_snapshot':
        digest = hashlib.sha256()
        for args in ([PG + 'pg_dumpall', '--globals-only'], [PG + 'psql', '-X', '-Atqc', 'SELECT datname FROM pg_database ORDER BY datname'], [PG + 'pg_dump', '-d', 'postgres', '--no-owner', '--no-privileges']):
            data = command(args)
            data = '\n'.join(line for line in data.splitlines() if not line.startswith(('\\restrict ', '\\unrestrict ')))
            digest.update(data.encode())
        return {'hash': digest.hexdigest()}
    project = Path(req['project']).resolve(strict=True)
    key = hashlib.sha256(str(project).encode()).hexdigest()[:16]
    state = Path.home() / '.local/state/selene-launcher' / key
    if action == 'setup':
        for role in ('backend', 'frontend'):
            result = subprocess.run(['systemctl', '--user', 'is-active', f'selene-{key}-{role}.service'], capture_output=True, text=True)
            if result.stdout.strip() in ('active', 'activating'):
                raise RuntimeError('Stop existing launcher services before running integration tests.')
        root = Path(tempfile.mkdtemp(prefix='selene-launcher-test-'))
        (root / '.fixture').write_text(str(project))
        command([PG + 'initdb', '-D', str(root / 'pg'), '-A', 'trust', '--no-locale', '-U', 'selene'])
        sockets = [socket.socket() for _ in range(3)]
        try:
            for sock in sockets:
                sock.bind(('127.0.0.1', 0))
            ports = [sock.getsockname()[1] for sock in sockets]
        finally:
            for sock in sockets:
                sock.close()
        command([PG + 'pg_ctl', '-D', str(root / 'pg'), '-l', str(root / 'pg.log'), '-o', f'-h 127.0.0.1 -p {ports[0]} -k {root}', '-w', 'start'])
        command([PG + 'createdb', '-h', '127.0.0.1', '-p', str(ports[0]), '-U', 'selene', 'selene'])
        (root / 'data').mkdir()
        cfg = {'data_dir': str(root / 'data'), 'database_url': f'postgres://selene@127.0.0.1:{ports[0]}/selene?sslmode=disable', 'http_port': ports[1], 'frontend_port': ports[2]}
        for name in ('config.json', 'original.json'):
            (root / name).write_text(json.dumps(cfg)); (root / name).chmod(0o600)
        return {'root': str(root), 'config': str(root / 'config.json'), 'frontend_url': f'http://127.0.0.1:{ports[2]}', 'key': key}
    if action == 'preserved_snapshot':
        root = Path(req['data']).expanduser()
        return {'hash': fingerprint(root)}
    root = Path(req['root']).resolve(strict=True)
    if root.parent != Path('/tmp') or not root.name.startswith('selene-launcher-test-') or (root / '.fixture').read_text() != str(project):
        raise RuntimeError('Not an owned fixture.')
    cfg = json.loads((root / 'original.json').read_text())
    if action == 'configure':
        cfg.update(req.get('values', {}))
        (root / 'config.json').write_text(json.dumps(cfg))
    elif action == 'identities':
        return {role: command(['systemctl', '--user', 'show', f'selene-{key}-{role}.service', '--value', '-p', 'InvocationID']) for role in ('backend', 'frontend')}
    elif action == 'backend_failure':
        runtime = root / 'data/benchmark-runtime/11111111-1111-4111-8111-111111111111'
        runtime.mkdir(parents=True)
        (runtime / 'process.json').write_text('{"legacy":true}')
    elif action == 'clear_backend_failure':
        (root / 'data/benchmark-runtime/11111111-1111-4111-8111-111111111111/process.json').unlink()
    elif action == 'frontend_failure':
        path = root / 'failed-node'
        path.write_text('#!/bin/sh\nif [ "$1" = "--version" ]; then echo v22.24.0; exit 0; fi\nexit 1\n')
        path.chmod(0o700)
        cfg['node_binary'] = str(path)
        (root / 'config.json').write_text(json.dumps(cfg))
    elif action == 'occupy':
        unit = 'selene-fixture-port-' + key
        command(['systemd-run', '--user', '--quiet', '--unit', unit, '--property=RuntimeMaxSec=300', '/usr/bin/python3', '-m', 'http.server', str(cfg['frontend_port']), '--bind', '127.0.0.1'])
    elif action == 'release_port':
        command(['systemctl', '--user', 'stop', 'selene-fixture-port-' + key])
    elif action == 'foreign_unit':
        command(['systemd-run', '--user', '--quiet', '--unit', f'selene-{key}-frontend.service', '--description=Unrelated integration fixture', '--property=RuntimeMaxSec=300', '/usr/bin/sleep', '300'])
    elif action == 'foreign_alive':
        return {'alive': command(['systemctl', '--user', 'is-active', f'selene-{key}-frontend.service']) == 'active'}
    elif action == 'release_foreign':
        description = command(['systemctl', '--user', 'show', f'selene-{key}-frontend.service', '--value', '-p', 'Description'])
        if description != 'Unrelated integration fixture':
            raise RuntimeError('Refusing to stop an unknown unit.')
        command(['systemctl', '--user', 'stop', f'selene-{key}-frontend.service'])
    elif action == 'teardown':
        command([PG + 'pg_ctl', '-D', str(root / 'pg'), '-m', 'fast', '-w', 'stop'])
        shutil.rmtree(root)
    else:
        raise RuntimeError('Unknown fixture action.')
    return {'ok': True}


if __name__ == '__main__':
    print(json.dumps(main(json.load(sys.stdin))))
