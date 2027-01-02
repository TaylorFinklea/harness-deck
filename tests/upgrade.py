#!/usr/bin/env python3
"""Isolated upgrade / rollback rehearsal for a Harness Deck desktop install.

    python3 tests/upgrade.py                 # from v0.2.19 to this checkout
    python3 tests/upgrade.py --old v0.2.19 --keep

Builds the old release from its local git tag (git archive, no network) and
the current core + helper + `hdeck` alias from this checkout, then walks two
synthetic installs through old -> current -> rollback -> current again ->
restore-from-backup, on 127.0.0.1 only. HOME, XDG_CONFIG_HOME and
HARNESS_DECK_CONFIG point into a temp directory; PATH is /usr/bin:/bin so no
installed hdeck or Tailscale CLI is ever reached. Stdlib only. See
docs/UPGRADE.md for what each stage proves and the rollback limits.
"""
import argparse, contextlib, hashlib, http.client, json, os, re, shutil
import socket, ssl, subprocess, sys, tempfile, time, uuid
from pathlib import Path
from typing import Any

REPO = Path(__file__).resolve().parents[1]
LOCAL = {'Content-Type': 'application/json', 'X-Hdeck-Local': '1'}
# Files the current build may add beside the seeded data. Everything else
# that changes or appears is a preservation failure.
TRANSIENT = re.compile(r'(^|/)(connect/.*|[^/]*\.lock|serve\.log)$')


def step(msg):
    print('  ok  ' + msg, flush=True)


def free_port():
    with socket.socket() as s:
        s.bind(('127.0.0.1', 0))
        return s.getsockname()[1]


# ---------------------------------------------------------------- builds

def build(tmp, old_tag):
    env = dict(os.environ, GOPROXY='off', GOWORK='off', GOFLAGS='', CGO_ENABLED='0')
    sha = subprocess.check_output(['git', '-C', str(REPO), 'rev-parse', '--short', 'HEAD'], text=True).strip()
    src = tmp / 'src-old'
    src.mkdir()
    archive = subprocess.run(['git', '-C', str(REPO), 'archive', '--format=tar', 'refs/tags/' + old_tag],
                             check=True, capture_output=True).stdout
    subprocess.run(['tar', '-x', '-C', str(src)], input=archive, check=True)
    bins = {}
    for name, root, version in [('old', src, old_tag.lstrip('v')), ('new', REPO, 'upgrade-' + sha)]:
        out = tmp / ('bin-' + name)
        out.mkdir()
        ld = f'-X main.version={version} -X main.commit={sha if name == "new" else old_tag}'
        subprocess.run(['go', 'build', '-trimpath', '-ldflags', ld, '-o', str(out / 'harness-deck'),
                        './cmd/harness-deck'], cwd=root, env=env, check=True)
        (out / 'hdeck').symlink_to('harness-deck')   # what bin.install_symlink does
        bins[name] = out / 'hdeck'
    subprocess.run(['go', 'build', '-trimpath', '-tags', 'ts_omit_logtail', '-o',
                    str(tmp / 'bin-new' / 'harness-deck-tsnet'), '.'],
                   cwd=REPO / 'helper', env=env, check=True)
    return bins, version_of(bins['old']), version_of(bins['new'])


def version_of(binary):
    return subprocess.check_output([str(binary), 'version'], text=True,
                                   env={'PATH': '/usr/bin:/bin', 'HOME': '/nonexistent'}).strip()


def check_formula_inputs():
    """Static check of what GoReleaser turns into the Homebrew formula."""
    text = (REPO / '.goreleaser.yaml').read_text()
    for needle in ['binary: harness-deck\n', 'binary: harness-deck-tsnet\n',
                   'bin.install "harness-deck"\n', 'bin.install "harness-deck-tsnet"\n',
                   'bin.install_symlink "harness-deck" => "hdeck"',
                   'run [opt_bin/"harness-deck", "serve"]']:
        assert needle in text, 'formula input missing: ' + needle.strip()
    assert text.count('service: |') == 1, 'expected exactly one brew service'
    archive = text.split('archives:', 1)[1].split('\n\n', 1)[0]
    assert 'harness-deck\n' in archive and 'harness-deck-tsnet' in archive, 'archive must ship both binaries'
    step('.goreleaser.yaml: both binaries archived + installed, hdeck alias, one service (opt_bin serve)')


# ---------------------------------------------------------------- an isolated install

class Install:
    def __init__(self, root, bins, cfg_extra):
        self.root, self.bins = root, bins
        self.home = root / 'home'
        self.cfg = self.home / '.config' / 'harness-deck' / 'config.json'
        self.cfg.parent.mkdir(parents=True)
        self.port = free_port()
        self.title = 'Central review ' + uuid.uuid4().hex
        self.env = {'HOME': str(self.home), 'XDG_CONFIG_HOME': str(self.home / '.config'),
                    'HARNESS_DECK_CONFIG': str(self.cfg), 'PATH': '/usr/bin:/bin',
                    'TMPDIR': str(root), 'LANG': 'C'}
        self.ctx = None
        cfg = {'bind': '127.0.0.1', 'port': self.port,
               'central_dir': '~/deck/reports',
               'alerts': {'dir': '~/deck/alerts'},
               'scan_roots': ['~/work'], 'project_markers': ['.docs/ai', '.fixture'],
               'future_option': {'kept': 'verbatim'}}
        cfg.update(cfg_extra(self))
        self.cfg.write_text(json.dumps(cfg, indent=2) + '\n')

    @property
    def scheme(self):
        return 'https' if self.ctx else 'http'

    def cli(self, which, *args, check=True):
        p = subprocess.run([str(self.bins[which]), *args], cwd=self.home, env=self.env,
                           capture_output=True, text=True, timeout=60)
        if check and p.returncode:
            raise AssertionError(f'hdeck {" ".join(args)} exited {p.returncode}: {p.stderr[-400:]}')
        return p

    def request(self, method, path, body=None, port=None, tls=None, raw=False) -> Any:
        port = port or self.port
        if tls is None:  # only the configured listener speaks TLS; the console is plain loopback HTTP
            tls = self.ctx if port == self.port else False
        c = (http.client.HTTPSConnection('127.0.0.1', port, context=tls, timeout=5) if tls
             else http.client.HTTPConnection('127.0.0.1', port, timeout=5))
        try:
            c.request(method, path, None if body is None else json.dumps(body), LOCAL)
            r = c.getresponse()
            data = r.read()
        finally:
            c.close()
        if raw:
            return r.status, data
        assert r.status == 200, (method, path, r.status, data[:200])
        return json.loads(data) if 'json' in (r.getheader('Content-Type') or '') else data

    def runs(self, **kw):
        body = self.get('/api/reports', **kw)
        assert not body.get('errors'), body['errors']
        return {r['run']: r for r in body['reports']}

    def get(self, path, **kw) -> Any:
        return self.request('GET', path, **kw)

    def post(self, path, body, **kw) -> Any:
        return self.request('POST', path, body, **kw)

    def ready(self):
        runs = self.runs()
        return runs.get('review', {}).get('title') == self.title and 'plan' in runs

    def console(self):
        """The current build's loopback console port (absent under the old build)."""
        f = self.cfg.parent / 'connect' / 'port'
        return int(f.read_text()) if f.exists() else None

    @contextlib.contextmanager
    def serving(self, which, ready):
        if which == 'new':
            (self.cfg.parent / 'connect' / 'port').unlink(missing_ok=True)
        log = (self.root / 'serve.log').open('ab')
        proc = subprocess.Popen([str(self.bins[which]), 'serve'], cwd=self.home, env=self.env,
                                stdout=log, stderr=log, stdin=subprocess.DEVNULL)
        try:
            deadline = time.time() + 15
            while True:
                if proc.poll() is not None:
                    raise AssertionError(f'{which} serve exited: ' + (self.root / 'serve.log').read_text()[-600:])
                try:
                    if which == 'new':
                        assert self.console()
                        identity = json.loads((self.cfg.parent / 'connect/network.json').read_text())['host_id']
                        network = self.get('/api/local/network', port=self.console(), tls=False)
                        assert identity and network['host_id'] == identity
                    if ready() and proc.poll() is None:
                        break
                except (OSError, AssertionError, ValueError):
                    pass
                if time.time() > deadline:
                    raise AssertionError(f'{which} serve never became ready')
                time.sleep(0.1)
            yield proc
        finally:
            proc.terminate()
            proc.wait(timeout=10)
            log.close()

    def snapshot(self):
        out = {}
        for p in sorted(self.home.rglob('*')):
            rel = p.relative_to(self.home).as_posix()
            if p.is_file() and not TRANSIENT.search(rel):
                out[rel] = hashlib.sha256(p.read_bytes()).hexdigest()
        return out

    def expect_preserved(self, baseline, added=()):
        now = self.snapshot()
        changed = sorted(k for k in baseline if now.get(k) != baseline[k] and k not in added)
        extra = sorted(set(now) - set(baseline) - set(added))
        assert not changed and not extra, f'changed={changed} unexpected={extra}'
        return len(baseline)


# ---------------------------------------------------------------- fixtures

def report(run, title, status, ask=None, where='central') -> dict[str, Any]:
    blocks: list[dict[str, Any]] = [{'type': 'prose', 'markdown': f'Synthetic {where} evidence for {run}.'}]
    if ask:
        blocks.append({'type': 'ask', 'id': ask, 'prompt': 'Pick a route', 'mode': 'choice',
                       'options': ['North', 'South']})
    return {'schema': 'harness-deck/report@1', 'id': run, 'project': None, 'title': title,
            'harness': 'codex', 'status': status, 'created': '2026-12-17T09:00:00Z', 'blocks': blocks}


def seed_files(inst, project_name):
    work = inst.home / 'work'
    for name in [project_name, 'hide-me']:
        (work / name / '.docs' / 'ai').mkdir(parents=True)
    runs = [(inst.home / 'deck' / 'reports' / project_name / 'review', inst.title, 'awaiting-review', 'route', 'central'),
            (work / project_name / '.harness' / 'plan', 'Project plan', 'awaiting-review', 'ship', 'project'),
            (work / 'hide-me' / '.harness' / 'secret', 'Hidden project report', 'done', None, 'project')]
    for d, title, status, ask, where in runs:
        d.mkdir(parents=True)
        r = report(d.name, title, status, ask, where)
        r['project'] = project_name if 'hide-me' not in str(d) else 'hide-me'
        (d / 'report.json').write_text(json.dumps(r, indent=2) + '\n')
        inst.cli('old', 'validate', str(d / 'report.json'))
        # Nobody answers within the second in which a report is written. There the order is not
        # known, and an answer from the old build would be asked for once more.
        os.utime(d / 'report.json', (time.time() - 60,) * 2)


def seed_live(inst, project):
    """Answers, alert history and a hidden project, written by the old build."""
    for value in ['North', 'South']:   # this build asks for no proof of what was shown
        assert inst.post(f'/r/{project}/review/respond', {'block': 'route', 'value': value, 'note': 'via old build'})['ok']
    alert = inst.post('/api/alerts', {'project': project, 'key': 'nightly', 'title': 'Nightly backup failed',
                                      'severity': 'warning', 'source': 'upgrade-fixture'})['alert']
    inst.post(f'/api/alerts/{project}/{alert["id"]}', {'request_id': 'fixture-note', 'kind': 'comment', 'text': 'Seen before upgrade'})
    inst.post(f'/api/alerts/{project}/{alert["id"]}', {'request_id': 'fixture-ack', 'action': 'ack'})
    inst.post('/api/projects/toggle', {'name': 'hide-me', 'enabled': False})
    inst.post('/api/projects/reorder', {'order': [project]})


def check_data(inst, project, plan_answered, port=None):
    """What a user sees: reports, answer history, alert log, hidden project."""
    kw = {'port': port} if port else {}
    reports = inst.runs(**kw)
    assert set(reports) == {'review', 'plan'}, f'expected review+plan only (hide-me hidden), got {sorted(reports)}'
    assert reports['review']['source'] == 'central' and reports['plan']['source'] == 'project'
    assert reports['review']['open_asks'] == 0
    assert reports['plan']['open_asks'] == (0 if plan_answered else 1)
    route = json.loads((inst.home / 'deck/reports' / project / 'review/responses.json').read_text())['responses']['route']
    assert route['value'] == 'South' and route['prior'][0]['value'] == 'North'
    page = inst.get(f'/r/{project}/review', **kw)
    assert b'via old build' in page and b'Synthetic central evidence' in page
    alerts = inst.get('/api/alerts', **kw)
    assert 'Nightly backup failed' in json.dumps(alerts)
    thread, = (inst.home / 'deck/alerts' / project).glob('*.json')
    record = json.loads(thread.read_text())
    assert record['state'] == 'acked' and 'Seen before upgrade' in [n.get('text') for n in record['notes']]
    found = {p['name']: p['enabled'] for p in inst.get('/api/projects', **kw)['discovered']}
    assert found == {project: True, 'hide-me': False}, found
    plan_resp = inst.home / 'work' / project / '.harness/plan/responses.json'
    assert plan_resp.exists() == plan_answered
    if plan_answered:
        assert json.loads(plan_resp.read_text())['responses']['ship']['value'] == 'South'


def backup(inst):
    """What docs/UPGRADE.md tells the user to copy: config dir + data dirs, minus connect/."""
    dest = inst.root / 'backup'
    for rel in ['.config/harness-deck', 'deck', 'work']:
        shutil.copytree(inst.home / rel, dest / rel, symlinks=True,
                        ignore=shutil.ignore_patterns('connect', '*.lock'))
    return dest


def restore(inst, dest):
    """Put the backup back while keeping the host's network identity."""
    for rel in ['deck', 'work']:
        shutil.rmtree(inst.home / rel)
        shutil.copytree(dest / rel, inst.home / rel, symlinks=True)
    cfgdir = inst.home / '.config/harness-deck'
    for p in cfgdir.iterdir():
        if p.name != 'connect':
            shutil.rmtree(p) if p.is_dir() else p.unlink()
    shutil.copytree(dest / '.config/harness-deck', cfgdir, dirs_exist_ok=True, symlinks=True)


# ---------------------------------------------------------------- scenario 1: default loopback

def scenario_local(tmp, bins):
    print('\n[1] default loopback install (bind 127.0.0.1, no TLS)')
    inst = Install(tmp / 'local', bins, lambda i: {})
    project = 'atlas'
    seed_files(inst, project)
    ready = inst.ready

    with inst.serving('old', ready):
        seed_live(inst, project)
        check_data(inst, project, plan_answered=False)
    base = inst.snapshot()
    saved = backup(inst)
    step(f'old build seeded {len(base)} files: 2 reports, answer history, alert log, hidden project, settings; backup taken')

    host = None
    plan_resp = f'work/{project}/.harness/plan/responses.json'
    answer = lambda: json.loads((inst.home / plan_resp).read_text())['responses']['ship']

    def asks_once_more(expected):
        """If the report is written after the answer, only an answer without its words is asked again."""
        plan = (inst.home / plan_resp).with_name('report.json')
        before = plan.stat().st_mtime
        for when, open_asks in [(time.time() + 60, int(expected)), (before, 0)]:
            os.utime(plan, (when, when))
            deadline = time.time() + 8
            while True:   # the index follows within two seconds
                page = inst.get(f'/r/{project}/plan')
                shown = (inst.runs()['plan']['open_asks'], int(b'Deck does not know what this was given to' in page))
                if shown == (open_asks, open_asks) and (expected or time.time() > deadline - 5):
                    break
                assert time.time() < deadline, (when, open_asks, shown)
                time.sleep(0.1)

    for stage in ['upgrade', 'rollback', 're-upgrade']:
        which = 'old' if stage == 'rollback' else 'new'
        answered = stage != 'upgrade'
        with inst.serving(which, ready):
            check_data(inst, project, plan_answered=answered)
            if which == 'new':
                net = inst.get('/api/local/network')
                assert net['mode'] == 'local' and net['state'] == 'ready' and not net['share'], net
                assert net['helper'] is True, 'helper not found next to the core binary'
                host = host or net['host_id']
                assert net['host_id'] == host, 'host identity changed'
                inbox = inst.get(f'/api/local/hosts/{host}/inbox')
                assert len(inbox['reports']) == 2 and len(inbox['alerts']) == 1, inbox
                shell = inst.get('/')
                assert b'<html' in shell.lower()
                printed = inst.cli('new', 'open', '--print').stdout.strip().rstrip('/')
                assert printed == f'http://127.0.0.1:{inst.port}', printed
                doc = inst.cli('new', 'doctor', '--json', check=False)
                names = {c['name']: c['status'] for c in json.loads(doc.stdout)}
                assert doc.returncode == 0, doc.stdout
                assert set(names) == {'config', 'network', 'usage', 'projects', 'public_url', 'push', 'service', 'server'}, names
                assert all(s == 'ok' for s in names.values()), names
                if stage == 'upgrade':
                    step('current build: same data, local-only, helper found via hdeck alias, '
                         f'host {host[:8]}…, open --print = loopback, dashboard shell served')
                    step('doctor --json exit 0: ' + ', '.join(sorted(names)) + ' (no tailscale/firewall/exposure probes)')
                    page = inst.get(f'/r/{project}/plan').decode()
                    asked = re.search(r'data-block-id="ship" data-asked="([0-9a-f]{64})"', page)[1]
                    r = inst.post(f'/r/{project}/plan/respond', {'block': 'ship', 'value': 'South', 'note': 'via new build', 'asked': asked})
                    assert r['ok']
                    assert inst.runs()['plan']['open_asks'] == 0
                    assert answer()['asked']['prompt'] == 'Pick a route', 'the words have to be kept'
                    asks_once_more(False)
                else:
                    asks_once_more(True)
            else:
                # The old build does not know the words. Its next answer drops them.
                assert inst.post(f'/r/{project}/plan/respond', {'block': 'ship', 'value': 'South', 'note': 'via old build'})['ok']
                assert 'asked' not in answer() and answer()['prior'][0]['note'] == 'via new build'
            n = inst.expect_preserved(base, added=(plan_resp,))
        msg = {'upgrade': f'upgrade: {n} seeded files byte-identical; new answer stored in the project (.harness/plan)',
               'rollback': 'rollback to old: old build reads everything incl. the answer made by the new build, and answers again',
               're-upgrade': 're-upgrade: same host ID, same data, answer still there; asked once more only if its words are unknown'}[stage]
        step(msg)
    assert inst.snapshot()[plan_resp], 'new answer must persist'

    restore(inst, saved)
    with inst.serving('old', ready):
        check_data(inst, project, plan_answered=False)
    inst.expect_preserved(base)
    step('restore backup + old build: exact pre-upgrade bytes; answer made after the backup is gone (expected)')
    with inst.serving('new', ready):
        net = inst.get('/api/local/network')
        assert net['host_id'] == host and net['mode'] == 'local'
    step('current build after restore: network state (connect/) untouched, same host ID')


# ---------------------------------------------------------------- scenario 2: custom HTTPS listener

def scenario_custom(tmp, bins):
    print('\n[2] existing custom HTTPS listener (loopback fixture cert)')
    root = tmp / 'custom'
    root.mkdir()
    (root / 'cert.cnf').write_text('[req]\ndistinguished_name=dn\nprompt=no\nx509_extensions=ext\n'
                                   '[dn]\nCN=127.0.0.1\n[ext]\nsubjectAltName=IP:127.0.0.1\n'
                                   'basicConstraints=critical,CA:TRUE\n')
    subprocess.run(['openssl', 'req', '-x509', '-nodes', '-newkey', 'rsa:2048', '-days', '2',
                    '-keyout', 'fixture.key', '-out', 'fixture.pem', '-config', 'cert.cnf'],
                   cwd=root, check=True, capture_output=True)

    def extra(i):
        return {'public_url': f'https://127.0.0.1:{i.port}',
                'tls': {'cert': str(root / 'fixture.pem'), 'key': str(root / 'fixture.key')}}
    inst = Install(root, bins, extra)
    credentials = {p: p.read_bytes() for p in [root / 'fixture.pem', root / 'fixture.key']}
    inst.ctx = ssl.create_default_context(cafile=str(root / 'fixture.pem'))
    project = 'beacon'
    seed_files(inst, project)
    legacy_up = inst.ready
    with inst.serving('old', legacy_up):
        seed_live(inst, project)
        check_data(inst, project, plan_answered=False)
    base = inst.snapshot()
    step('old build serves the full dashboard over fixture HTTPS on 127.0.0.1')

    def console_get(path):
        return inst.get(path, port=inst.console(), tls=False)
    new_up = lambda: legacy_up() and console_get('/api/local/network')['state'] == 'ready'
    with inst.serving('new', new_up):
        net = console_get('/api/local/network')
        assert net['mode'] == 'custom' and net['share'] is True, net
        host = net['host_id']
        cport = inst.console()
        assert cport != inst.port
        check_data(inst, project, plan_answered=False)            # legacy HTTPS still complete
        check_data(inst, project, plan_answered=False, port=cport)  # and the loopback console
        assert inst.request('GET', '/api/local/network', raw=True)[0] == 404, 'local API leaked onto the custom listener'
        assert inst.cli('new', 'open', '--print').stdout.strip().rstrip('/') == f'http://127.0.0.1:{cport}'
        step(f'upgrade: custom listener kept, separate console on :{cport}, open --print points there')
        out = json.loads(inst.cli('new', 'network', 'set', 'local').stdout)
        assert out['mode'] == 'local'
        time.sleep(0.3)
        try:
            closed = inst.request('GET', '/api/reports', raw=True)[0] != 200
        except OSError:
            closed = True
        assert closed, 'custom listener still answering after network set local'
        doc = inst.cli('new', 'doctor', '--json', check=False)
        checks = {c['name']: c for c in json.loads(doc.stdout)}
        assert doc.returncode == 0 and not {'tailscale', 'firewall', 'exposure'} & set(checks), doc.stdout
        assert checks['network']['status'] == 'warn' and 'inactive' in checks['network']['detail'], checks['network']
        step('hdeck network set local: full HTTPS listener closed, console answers; '
             'doctor exit 0 and warns the config.json listener is inactive')
        inst.expect_preserved(base)

    with inst.serving('old', legacy_up):
        check_data(inst, project, plan_answered=False)
    inst.expect_preserved(base)
    step('rollback LIMIT: old build ignores connect/network.json and re-opens the HTTPS listener')

    with inst.serving('new', lambda: console_get('/api/local/network')['host_id']):
        net = console_get('/api/local/network')
        assert net['mode'] == 'local' and net['host_id'] == host, net
        try:
            assert inst.request('GET', '/api/reports', raw=True)[0] != 200
        except OSError:
            pass
        check_data(inst, project, plan_answered=False, port=inst.console())
    assert all(p.read_bytes() == body for p, body in credentials.items()), 'fixture certificate changed'
    inst.expect_preserved(base)
    step('re-upgrade: still local (choice survives rollback), same host ID, config + cert bytes unchanged')


def main():
    ap = argparse.ArgumentParser(description=__doc__.split('\n\n')[0])
    ap.add_argument('--old', default='v0.2.19', help='git tag of the installed release (default v0.2.19)')
    ap.add_argument('--keep', action='store_true', help='keep the temp directory for inspection')
    args = ap.parse_args()
    if not __debug__:
        ap.error("This check requires Python assertions. Disable optimization.")
    if not re.fullmatch(r'v[0-9]+\.[0-9]+\.[0-9]+', args.old):
        ap.error("Expected a local release tag such as v0.2.19")
    tmp = Path(tempfile.mkdtemp(prefix='hdeck-upgrade-')).resolve()
    try:
        print(f'workdir {tmp}')
        check_formula_inputs()
        bins, old_v, new_v = build(tmp, args.old)
        step(f'built old: {old_v!r}')
        step(f'built new: {new_v!r} + harness-deck-tsnet + hdeck alias')
        scenario_local(tmp, bins)
        scenario_custom(tmp, bins)
        print('\nPASS: upgrade, rollback, re-upgrade and backup restore preserve reports, answers, alerts and settings')
    finally:
        if args.keep:
            print(f'kept {tmp}')
        else:
            shutil.rmtree(tmp, ignore_errors=True)


if __name__ == '__main__':
    sys.exit(main())
