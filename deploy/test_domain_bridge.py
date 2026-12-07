import hashlib
import importlib.util
from pathlib import Path
import unittest
import tempfile
from unittest.mock import patch, call

spec = importlib.util.spec_from_file_location('bridge', Path(__file__).with_name('domain-bridge.py'))
bridge = importlib.util.module_from_spec(spec)
spec.loader.exec_module(bridge)


class PolicyTests(unittest.TestCase):
    def setUp(self):
        self.workspaces = [{'userId': 'u', 'adminId': 'w'}]

    def site(self, id, host, settings=None, admin='w'):
        return {'id': id, 'userId': 'u', 'adminId': admin, 'baseUrl': 'https://' + host, 'name': id, 'settings': settings or {}}

    def hosts(self, sites, bindings=(), accounts=()):
        return {v['host'] for v in bridge.policy_references(sites, bindings, accounts, self.workspaces)}

    def test_shared_host_removed_only_after_last_reference(self):
        a, b = self.site('a', 'shared.example'), self.site('b', 'shared.example')
        self.assertEqual(self.hosts([a, b]), {'shared.example'})
        self.assertEqual(self.hosts([b]), {'shared.example'})
        self.assertEqual(self.hosts([]), set())

    def test_group_override_default_and_legacy(self):
        site = self.site('a', 'manage.example', {'defaultApiUrl': 'https://api.example/prefix', 'apiUrlManaged': True, 'groupApiUrls': {'g': 'https://group.example'}})
        self.assertEqual(self.hosts([site]), {'api.example', 'group.example'})
        self.assertEqual(bridge.effective(site, 'g', 'https://old.example'), 'https://group.example')
        self.assertEqual(bridge.effective(site, 'other', 'https://old.example'), 'https://api.example/prefix')
        self.assertEqual(bridge.effective(self.site('legacy', 'manage.example'), 'g', 'https://legacy.example'), 'https://legacy.example')

    def test_deleted_site_does_not_break_remaining_forwarding_account(self):
        account = {'id': 10, 'apiUrl': 'https://api.example/v1'}
        self.assertEqual(self.hosts([], accounts=[account]), {'api.example'})
        self.assertEqual(self.hosts([]), set())

    def test_workspace_scope_and_invalid_hosts(self):
        self.assertEqual(self.hosts([self.site('a', 'foreign.example', admin='other')]), set())
        for raw in [None, '', 'localhost', '*.example.com', '127.0.0.1', 'http://[::1]', 'evil.example;touch /tmp/pwn', 'foo.local']:
            self.assertIsNone(bridge.hostname(raw), raw)

    def test_dry_run_only_reports_policy_delta(self):
        b = bridge.Bridge({})
        with patch.object(b, 'snapshot', return_value=(['new.example'], [], [])), patch.object(b, 'runtime', return_value=(['old.example'], 'old')), patch.object(b, 'state') as state, patch.object(bridge, 'publish_policy') as publish:
            self.assertEqual(b.step(dry_run=True), {'add': ['new.example'], 'remove': ['old.example'], 'count': 1})
            state.assert_not_called()
            publish.assert_not_called()

    def test_marks_success_only_after_exact_version_is_applied(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'hosts.json'
            path.write_bytes(b'["old.example"]')
            payload = b'["new.example"]\n'
            version = hashlib.sha256(payload).hexdigest()
            b = bridge.Bridge({'policyFile': str(path)})
            b.pending, b.pending_since = ('new.example',), 0
            with patch.object(b, 'snapshot', return_value=(['new.example'], [], [])), patch.object(b, 'runtime', side_effect=[(['old.example'], 'old'), (['new.example'], 'wrong'), (['new.example'], version)]), patch.object(b, 'state') as state, patch.object(bridge.time, 'monotonic', return_value=20), patch.object(bridge.time, 'sleep'):
                self.assertEqual(b.step(), {'changed': True, 'count': 1, 'version': version})
            self.assertEqual(path.read_bytes(), payload)
            state.assert_has_calls([call('pending', ['old.example'], []), call('applying', ['old.example'], []), call('synced', ['new.example'], [])])

    def test_version_timeout_never_marks_policy_synced(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'hosts.json'
            b = bridge.Bridge({'policyFile': str(path)})
            b.pending, b.pending_since = ('new.example',), 0
            with patch.object(b, 'snapshot', return_value=(['new.example'], [], [])), patch.object(b, 'runtime', return_value=(['old.example'], 'old')), patch.object(b, 'state') as state, patch.object(bridge.time, 'monotonic', side_effect=[20, 20, 20, 33]), patch.object(bridge.time, 'sleep'):
                self.assertTrue(b.step()['waiting_for_version'])
            self.assertEqual(state.call_args.args[:3], ('failed', ['old.example'], []))

    def test_matched_policy_does_not_rewrite_file(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / 'hosts.json'
            payload = b'["new.example"]\n'
            path.write_bytes(payload)
            b = bridge.Bridge({'policyFile': str(path)})
            with patch.object(b, 'snapshot', return_value=(['new.example'], [], [])), patch.object(b, 'runtime', return_value=(['new.example'], hashlib.sha256(payload).hexdigest())), patch.object(b, 'state'), patch.object(bridge, 'publish_policy') as publish:
                self.assertFalse(b.step()['changed'])
            publish.assert_not_called()


if __name__ == '__main__':
    unittest.main()
