import importlib.util
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('selene_wsl', Path(__file__).parents[1] / 'selene_wsl.py')
launcher = importlib.util.module_from_spec(spec)
spec.loader.exec_module(launcher)


class LauncherSafetyTest(unittest.TestCase):
    def instance(self):
        value = launcher.Launcher.__new__(launcher.Launcher)
        value.key = 'fixture'
        value.owner = {'cookie': 'a' * 64, 'config_hash': 'fixture'}
        value.state = Path('/tmp/launcher-unit-test')
        value.pgport = 5432
        value.cfg = {'database_url': 'postgres://user:sensitive@127.0.0.1:5432/test', 'postgres_cluster': '16/main'}
        value.pgenv = {}
        return value

    def test_unit_identity_is_required_before_stop(self):
        value = self.instance()
        with patch.object(launcher, 'run', return_value=subprocess.CompletedProcess([], 0, 'LoadState=loaded\nActiveState=active\nDescription=Unrelated\n')) as run:
            with self.assertRaises(launcher.LauncherError):
                value.stop_roles(['frontend', 'backend'])
            self.assertTrue(all('stop' not in call.args[0] for call in run.call_args_list))

    def test_stale_record_does_not_imply_running_process(self):
        with patch.object(launcher, 'run', return_value=subprocess.CompletedProcess([], 0, 'LoadState=not-found\n')):
            self.assertEqual(self.instance().inspect('backend'), 'stopped')

    def test_anchor_lock_prevents_duplicates_and_releases_on_stop(self):
        with tempfile.TemporaryDirectory() as root:
            value = self.instance()
            value.state = Path(root)
            value.owner_path = value.state / 'owner.json'
            value.owner_path.write_text(json.dumps(value.owner))
            value.owner_path.chmod(0o600)
            def waiting(_seconds):
                self.assertTrue(value.anchor_held())
                value.hold()  # A duplicate exits immediately at the kernel lock.
            with patch.object(value, 'inspect', side_effect=['active', 'stopped', 'stopped']), patch.object(launcher.time, 'sleep', side_effect=waiting):
                value.hold()
            self.assertFalse(value.anchor_held())

    def test_only_explicit_matching_postgres_cluster_can_start(self):
        value = self.instance()
        commands = []
        def run(args, **kwargs):
            commands.append(args)
            output = json.dumps([{'version': '16', 'cluster': 'main', 'port': '5432', 'running': 0}]) if args[0] == 'pg_lsclusters' else '160013' if args[0] == 'psql' else ''
            return subprocess.CompletedProcess(args, 0, output)
        with patch.object(launcher, 'run', side_effect=run):
            value.database(start=True)
        self.assertIn(['sudo', '-n', 'systemctl', 'start', 'postgresql@16-main.service'], commands)
        self.assertFalse(any('pg_createcluster' in command for command in commands))

    def test_cluster_port_mismatch_never_starts_postgres(self):
        value = self.instance()
        with patch.object(launcher, 'run', return_value=subprocess.CompletedProcess([], 0, json.dumps([{'version': '16', 'cluster': 'main', 'port': '5433', 'running': 0}]))) as run:
            with self.assertRaises(launcher.LauncherError):
                value.database(start=True)
            self.assertEqual(run.call_count, 1)

    def test_unconfigured_stopped_cluster_is_not_started(self):
        value = self.instance()
        value.cfg.pop('postgres_cluster')
        with patch.object(launcher, 'run', return_value=subprocess.CompletedProcess([], 0, json.dumps([{'version': '16', 'cluster': 'main', 'port': '5432', 'running': 0}]))) as run:
            with self.assertRaises(launcher.LauncherError):
                value.database(start=True)
            self.assertEqual(run.call_count, 1)

    def test_logs_redact_credentials_capabilities_and_paths(self):
        value = self.instance()
        raw = ('postgres://user:sensitive@127.0.0.1/test\n'
               'token=another-secret\nAuthorization: Bearer hidden\n'
               + 'a' * 64 + '\n/home/person/private/data\nVITE ready\n')
        with patch.object(value, 'load_config'), patch.object(value, 'inspect'), patch.object(launcher, 'run', return_value=subprocess.CompletedProcess([], 0, raw)):
            output = value.logs()['logs']
        for secret in ('sensitive', 'another-secret', 'hidden', 'a' * 64, '/home/person/private/data'):
            self.assertNotIn(secret, output)
        self.assertIn('VITE ready', output)

    def test_database_query_cannot_override_loopback_destination(self):
        with tempfile.TemporaryDirectory() as root:
            path = Path(root) / 'config.json'
            path.write_text(json.dumps({'data_dir': root, 'database_url': 'postgres://user@127.0.0.1/test?host=example.com'}))
            path.chmod(0o600)
            value = self.instance()
            with patch.object(launcher, 'native', return_value=True):
                with self.assertRaises(launcher.LauncherError):
                    value.load_config(path)


if __name__ == '__main__':
    unittest.main()
