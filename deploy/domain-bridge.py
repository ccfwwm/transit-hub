#!/usr/bin/env python3
"""Publish TransitHub's exact-host policy and wait for Sub2API to apply it.

Runs on the Docker host, never inside the web container. No listener, Docker
socket mount, API credentials or executable commands are accepted from the UI.
"""
import argparse
import hashlib
import ipaddress
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import time
import urllib.parse

STATUS_URL = 'http://127.0.0.1:8080/internal/upstream-allowlist/status'
POLICY_FILE = Path('/var/lib/transithub/sub2api-allowlist/hosts.json')
MAX_POLICY_BYTES = 256 << 10


def hostname(raw):
    if not isinstance(raw, str):
        return None
    try:
        value = urllib.parse.urlsplit(raw).hostname if '://' in raw else raw
        value = (value or '').strip().lower().rstrip('.')
        if len(value) > 253 or '.' not in value or value.endswith(('.local', '.localhost', '.internal')):
            return None
        try:
            ipaddress.ip_address(value)
            return None
        except ValueError:
            pass
        if not all(re.fullmatch(r'[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?', part) for part in value.split('.')):
            return None
        return value
    except ValueError:
        return None


def effective(site, group='', account=''):
    settings = site.get('settings') or {}
    groups = settings.get('groupApiUrls') or {}
    if groups.get(group):
        return groups[group]
    if settings.get('defaultApiUrl'):
        return settings['defaultApiUrl']
    if settings.get('apiUrlManaged') or group in groups:
        return site['baseUrl']
    return account or site['baseUrl']


def policy_references(sites, bindings, accounts, workspaces):
    """Pure calculation; all retained forwarding accounts protect their host."""
    refs = set()
    allowed = {(v['userId'], v['adminId']) for v in workspaces}
    by_id = {v['id']: v for v in sites if (v['userId'], v['adminId']) in allowed}

    def add(uid, aid, raw, label):
        host = hostname(raw)
        if host:
            refs.add((uid, aid, host, label))

    for s in by_id.values():
        add(s['userId'], s['adminId'], effective(s), s['name'])
        for group in (s.get('settings') or {}).get('groupApiUrls', {}):
            add(s['userId'], s['adminId'], effective(s, group), s['name'] + ' · 分组 ' + group)
    account_owners = {}
    for b in bindings:
        owner = (b['userId'], b['adminId'])
        if owner not in allowed:
            continue
        account_owners.setdefault(str(b['accountId']), set()).add(owner)
        site = by_id.get(b['siteId'])
        raw = effective(site, b['groupId'], b.get('apiUrl', '')) if site else b.get('apiUrl', '')
        add(*owner, raw, '绑定账号 ' + str(b['accountId']))
    # Accounts outside TransitHub are still real consumers of the shared server
    # policy. They must be removed or reconfigured before their host disappears.
    for account in accounts:
        owners = account_owners.get(str(account['id'])) or allowed
        for owner in owners:
            add(*owner, account.get('apiUrl', ''), '现有账号 ' + str(account['id']))
    return [{'userId': u, 'adminId': a, 'host': h, 'label': label} for u, a, h, label in sorted(refs)]


def lit(value):
    return "'" + str(value).replace("'", "''") + "'"


class Bridge:
    def __init__(self, config):
        self.cfg = config
        self.pending = None
        self.pending_since = 0

    def cmd(self, args, timeout=45, input=None):
        result = subprocess.run(args, input=input, text=True, capture_output=True, timeout=timeout)
        if result.returncode:
            # Raw subprocess diagnostics can contain environment or SQL data.
            raise RuntimeError('本机命令失败：' + ' '.join(args[:3]))
        return result.stdout

    def sql(self, query, sub=False):
        c = self.cfg
        return self.cmd(['docker', 'exec', '-i', c['subPostgres'] if sub else c['postgres'], 'psql',
                         '-X', '-v', 'ON_ERROR_STOP=1', '-U', c['subDbUser'] if sub else c['dbUser'],
                         '-d', c['subDb'] if sub else c['db'], '-At'], input=query)

    def records(self, query, sub=False):
        return [json.loads(v) for v in self.sql(query, sub).splitlines() if v.startswith('{')]

    def snapshot(self):
        c = self.cfg
        workspaces = self.records("SELECT json_build_object('userId',user_id,'adminId',admin_account_id) FROM my_site_states WHERE rtrim(base_url,'/')=" + lit(c['targetUrl'].rstrip('/')))
        if not workspaces:
            raise RuntimeError('未找到目标 Sub2API 的监控工作区，保留当前配置')
        sites = self.records("SELECT json_build_object('id',id,'userId',user_id,'adminId',admin_account_id,'baseUrl',base_url,'settings',settings,'name',name) FROM upstream_sites")
        bindings = self.records("SELECT json_build_object('id',id,'userId',user_id,'adminId',workspace_admin_account_id,'siteId',upstream_site_id,'groupId',upstream_group_id,'accountId',admin_account_id,'apiUrl',upstream_api_url) FROM real_connections")
        # Read only URLs. Never request or export API Keys from this database.
        accounts = self.records("SELECT json_build_object('id',id,'apiUrl',credentials->>'base_url') FROM accounts WHERE deleted_at IS NULL AND credentials->>'base_url' IS NOT NULL", sub=True)
        refs = policy_references(sites, bindings, accounts, workspaces)
        manual = self.records("SELECT json_build_object('userId',user_id,'adminId',admin_account_id,'host',host) FROM upstream_domain_manual")
        owners = {(v['userId'], v['adminId']) for v in workspaces}
        desired = {v['host'] for v in refs}
        for v in manual:
            if (v['userId'], v['adminId']) in owners:
                host = hostname(v['host'])
                if not host:
                    raise RuntimeError('手动域名格式无效，保留当前配置')
                desired.add(host)
        return sorted(desired), refs, workspaces

    def runtime(self):
        try:
            raw = self.cmd(['docker', 'exec', self.cfg['container'], 'wget', '-qO-', STATUS_URL], timeout=5)
            receipt = json.loads(raw)
            hosts, version = receipt['hosts'], receipt['version']
            if (not isinstance(hosts, list) or not all(isinstance(v, str) and hostname(v) == v for v in hosts)
                    or len(set(hosts)) != len(hosts) or not re.fullmatch(r'[0-9a-f]{64}', version)):
                raise ValueError('invalid receipt')
            return sorted(hosts), version
        except (RuntimeError, ValueError, KeyError, TypeError, subprocess.TimeoutExpired) as exc:
            raise RuntimeError('无法读取 Sub2API 白名单生效版本') from exc

    def state(self, status, active, refs, error=''):
        q = "UPDATE upstream_domain_bridge SET target_url={target},active_hosts={hosts}::jsonb,external_refs={refs}::jsonb,status={status},error={error},updated_at=now() WHERE id=true".format(
            target=lit(self.cfg['targetUrl']), hosts=lit(json.dumps(active)), refs=lit(json.dumps(refs)), status=lit(status), error=lit(error))
        self.sql(q)

    def record_error(self, error):
        self.sql("UPDATE upstream_domain_bridge SET status='failed',error=" + lit(error) + ",updated_at=now() WHERE id=true")

    def seed(self):
        desired, refs, workspaces = self.snapshot()
        live, _ = self.runtime()
        owner = workspaces[0]
        # Existing vendor/native domains remain manually owned; existing site
        # and account domains become automatic and can disappear with references.
        for host in set(live) - set(desired):
            if hostname(host) != host:
                raise RuntimeError('现有白名单含非精确域名，请先核对')
            self.sql("INSERT INTO upstream_domain_manual(user_id,admin_account_id,host) VALUES(" + ','.join(lit(v) for v in [owner['userId'], owner['adminId'], host]) + ') ON CONFLICT DO NOTHING')
        self.state('synced', live, refs)
        return {'adopted': len(live), 'automatic': len(desired), 'manual': len(set(live) - set(desired))}

    def step(self, dry_run=False):
        desired, refs, _ = self.snapshot()
        active, active_version = self.runtime()
        if dry_run:
            return {'add': sorted(set(desired) - set(active)), 'remove': sorted(set(active) - set(desired)), 'count': len(desired)}

        path = Path(self.cfg.get('policyFile', POLICY_FILE))
        payload = (json.dumps(desired, separators=(',', ':')) + '\n').encode('ascii')
        if len(payload) > MAX_POLICY_BYTES:
            raise RuntimeError('白名单超出大小限制，保留当前配置')
        version = hashlib.sha256(payload).hexdigest()
        try:
            with path.open('rb') as current:
                file_matches = current.read(MAX_POLICY_BYTES + 1) == payload
        except FileNotFoundError:
            file_matches = False

        if file_matches and active == desired and active_version == version:
            self.pending = None
            self.state('synced', active, refs)
            return {'changed': False, 'count': len(active)}
        signature = tuple(desired)
        if desired != active:
            if signature != self.pending:
                self.pending, self.pending_since = signature, time.monotonic()
            self.state('pending', active, refs)
            if time.monotonic() - self.pending_since < 10:
                return {'pending': True}

        self.state('applying', active, refs)
        if not file_matches:
            publish_policy(path, payload)
        deadline = time.monotonic() + 12
        while time.monotonic() < deadline:
            try:
                hosts, applied_version = self.runtime()
                if hosts == desired and applied_version == version:
                    self.pending = None
                    self.state('synced', hosts, refs)
                    return {'changed': True, 'count': len(hosts), 'version': applied_version}
            except RuntimeError:
                pass
            time.sleep(1)
        self.state('failed', active, refs, '等待 Sub2API 确认白名单版本超时')
        return {'waiting_for_version': True, 'version': version}


def publish_policy(path, payload):
    with tempfile.NamedTemporaryFile(dir=path.parent, prefix='.hosts-', delete=False) as tmp:
        try:
            tmp.write(payload)
            tmp.flush()
            os.fchmod(tmp.fileno(), 0o644)
            os.fsync(tmp.fileno())
            os.replace(tmp.name, path)
            fd = os.open(path.parent, os.O_RDONLY | os.O_DIRECTORY)
            try:
                os.fsync(fd)
            finally:
                os.close(fd)
        finally:
            Path(tmp.name).unlink(missing_ok=True)


def main():
    import fcntl
    parser = argparse.ArgumentParser()
    parser.add_argument('--config', default='/etc/transithub/domain-bridge.json')
    parser.add_argument('--seed', action='store_true')
    parser.add_argument('--dry-run', action='store_true')
    args = parser.parse_args()
    os.umask(0o077)
    config = json.loads(Path(args.config).read_text())
    with open('/run/lock/transithub-domain-bridge.lock', 'w') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        bridge = Bridge(config)
        if args.seed:
            print(json.dumps(bridge.seed()), flush=True)
            return
        if args.dry_run:
            print(json.dumps(bridge.step(dry_run=True)), flush=True)
            return
        while True:
            try:
                result = bridge.step()
                if result.get('changed'):
                    print(json.dumps(result), flush=True)
            except Exception as e:
                print(type(e).__name__ + ': ' + str(e), flush=True)
                try:
                    bridge.record_error(str(e))
                except Exception:
                    pass
                # Do not restart-loop a broken deployment or overwrite newer
                # administrator changes; back off while keeping failures visible.
                time.sleep(45)
            time.sleep(5)


if __name__ == '__main__':
    main()
