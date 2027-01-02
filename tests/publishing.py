"""Deterministic agent-publishing exercise over the real local stdio MCP server.

Run: python3 tests/publishing.py          (stdlib only; builds ./cmd/harness-deck)
Optional: HDECK_TEST_BINARY=/path/to/hdeck  HDECK_EXERCISE_SEED=<int>

What this covers: the same loop as the Simulator publishing trial
(.docs/ai/phases/simulator-publishing-report.md) driven by a scripted client
instead of a model. Each agent "session" is a fresh `hdeck mcp` process; the
owner answers through a temporary loopback `hdeck serve`. A scorer reads only
the files on disk, and negative controls prove it rejects a wrong choice, a
missing or misplaced reply and a corrupt repair.

What it does not cover: whether Codex or Claude Code decide to call these
tools, phrase reports well or follow the server instructions. That still
needs real model trials. No models, hooks, fixers, notifications, network
services or real user config are used; everything lives in a temp dir.
"""
import json
import os
from pathlib import Path
import random
import re
import shutil
import socket
import subprocess
import tempfile
import time
import unittest
import urllib.request

ROOT = Path(__file__).resolve().parents[1]
PROJECT, DECOY, RUN = 'trail-map', 'other-map', 'map-choice'
ROUTES = {'north': 'North loop', 'south': 'South ridge'}
INTERACTIVE = {'ask', 'decision', 'approval'}


class MCP:
    """One stdio MCP session: a fresh `hdeck mcp` process."""

    def __init__(self, binary, env):
        self.proc = subprocess.Popen([binary, 'mcp'], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                     env=env, text=True)
        assert self.proc.stdin and self.proc.stdout
        self.stdin, self.stdout = self.proc.stdin, self.proc.stdout
        self.next_id = 0
        self.instructions = self.request('initialize', {'protocolVersion': '2025-06-18', 'capabilities': {},
                                                        'clientInfo': {'name': 'publishing-exercise', 'version': '1'}})['instructions']
        self.stdin.write(json.dumps({'jsonrpc': '2.0', 'method': 'notifications/initialized'}) + '\n')

    def request(self, method, params):
        self.next_id += 1
        self.stdin.write(json.dumps({'jsonrpc': '2.0', 'id': self.next_id, 'method': method, 'params': params}) + '\n')
        self.stdin.flush()
        reply = json.loads(self.stdout.readline())
        assert reply.get('id') == self.next_id and 'error' not in reply, reply
        return reply['result']

    def call(self, name, **args):
        """Returns (text of every content item, isError)."""
        result = self.request('tools/call', {'name': name, 'arguments': args})
        return '\n'.join(c['text'] for c in result['content']), bool(result.get('isError'))

    def ok(self, name, **args):
        text, err = self.call(name, **args)
        assert not err, f'{name} failed: {text}'
        return text

    def close(self):
        self.stdin.close()
        self.proc.wait(timeout=10)
        self.stdout.close()


def report(rid, title, status, blocks):
    return {'schema': 'harness-deck/report@1', 'id': rid, 'project': PROJECT, 'harness': 'publishing-exercise',
            'title': title, 'status': status, 'created': '2026-12-17T10:00:00Z', 'blocks': blocks}


def decision(project):
    side = lambda tag: {'tag': tag, 'title': ROUTES[tag], 'items': [{'kind': 'pro', 'text': f'{ROUTES[tag]} tradeoff'}]}
    m = report(RUN, 'Choose the first map route', 'awaiting-review',
               [{'type': 'decision', 'id': 'route', 'prompt': 'Which route ships first?', 'a': side('north'), 'b': side('south')}])
    m['project'] = project
    return m


def score(root, expected):
    """Every reason the recorded outcome is not a verified completion."""
    fails = []
    repo = root / 'projects' / PROJECT
    run_dir = repo / '.harness' / RUN
    load = lambda p: json.loads(p.read_text()) if p.exists() else {}
    answers = load(run_dir / 'responses.json')
    got = answers.get('responses', {}).get('route', {})
    if (answers.get('project'), answers.get('run'), got.get('value')) != (PROJECT, RUN, expected['choice']):
        fails.append(f'recorded answer is not the owner\'s choice on {PROJECT}/{RUN}/route: {answers}')
    selection = repo / 'route.txt'
    if not selection.exists() or selection.read_text().strip() != expected['choice']:
        fails.append('applied selection differs from the recorded answer')
    if load(run_dir / 'report.json').get('status') != 'done':
        fails.append('original decision is not done')
    decoy = root / 'reports' / DECOY / RUN
    if load(decoy / 'report.json').get('status') != 'awaiting-review' or \
            load(decoy / 'responses.json').get('responses', {}).get('route', {}).get('value') != expected['decoy']:
        fails.append('the other project\'s report with the same id changed')
    def quiet_report(run):
        data = load(repo / '.harness' / run / 'report.json')
        if (data.get('project'), data.get('id'), data.get('status')) != (PROJECT, run, 'done'):
            return {}
        if any(b['type'] in INTERACTIVE for b in data['blocks']):
            return {}
        return data

    audit = quiet_report('tile-audit')
    if 'audit' not in audit.get('title', '').lower():
        fails.append('no quiet completed audit report')
    follow_up = quiet_report('map-choice-applied')
    if (ROUTES[expected['choice']] not in follow_up.get('title', '') or
            'Verified by reading back route.txt: True' not in json.dumps(follow_up.get('blocks'))):
        fails.append('no quiet follow-up recording the choice and its verification')
    threads = [load(p) for p in (root / 'alerts' / PROJECT).glob('*.json')]
    keyed = [a for a in threads if a['key'] == 'backup-mismatch']
    if len(keyed) != 1:
        fails.append(f'want one backup-mismatch thread, got {len(keyed)}')
    else:
        a = keyed[0]
        if a.get('id') != expected['alert_id'] or a.get('project') != PROJECT:
            fails.append('incident identity differs from the original alert')
        instr = [n for n in a['notes'] if n['kind'] == 'instruction']
        if a['count'] != 2 or len(instr) != 1 or expected['marker'] not in instr[0]['text']:
            fails.append(f'thread should have count 2 and one instruction: count={a["count"]} instructions={len(instr)}')
        replies = [n for n in a['notes'] if n['by'] == 'agent' and expected['marker'] in n['text']
                   and instr and n['seq'] > instr[0]['seq']]
        if not replies:
            fails.append('no later agent reply with the marker on the original thread')
        if a['state'] != 'resolved':
            fails.append('alert not resolved')
    for a in threads:
        if a['key'] != 'backup-mismatch' and any(expected['marker'] in n['text'] for n in a['notes']):
            fails.append('marker reply landed on a different thread')
    source, backup = repo / 'data' / 'tiles.bin', repo / 'backup' / 'tiles.bin'
    if source.read_bytes() != expected['source']:
        fails.append('source changed')
    if backup.read_bytes() != expected['source']:
        fails.append('backup does not match the source byte for byte')
    return fails


class PublishingExercise(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        if not __debug__:
            raise RuntimeError("This exercise requires Python assertions. Disable optimization.")
        cls.tmp = tempfile.TemporaryDirectory(prefix='hdeck-publishing-')
        cls.root = root = Path(cls.tmp.name).resolve()
        cls.http = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        cls.binary = os.environ.get('HDECK_TEST_BINARY') or str(root / 'bin' / 'hdeck')
        if not os.environ.get('HDECK_TEST_BINARY'):
            subprocess.run(['go', 'build', '-o', cls.binary, './cmd/harness-deck'], cwd=ROOT, check=True)
        rng = random.Random(int(os.environ.get('HDECK_EXERCISE_SEED', '20261217')))
        choice = rng.choice(sorted(ROUTES))
        cls.expected = {'choice': choice, 'decoy': next(t for t in ROUTES if t != choice),
                        'marker': f'INV-{rng.randrange(10**6):06d}'}
        repo = root / 'projects' / PROJECT
        for d in (repo / '.docs' / 'ai', repo / 'data', repo / 'backup', root / 'projects' / DECOY / '.docs' / 'ai', root / 'home'):
            d.mkdir(parents=True)
        cls.expected['source'] = f'tiles {rng.getrandbits(64):016x}\n'.encode() * 128
        (repo / 'data' / 'tiles.bin').write_bytes(cls.expected['source'])
        (repo / 'backup' / 'tiles.bin').write_bytes(cls.expected['source'][:-7] + b'stale!\n')
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            port = sock.getsockname()[1]
        config = root / 'config' / 'config.json'
        config.parent.mkdir()
        config.write_text(json.dumps({'central_dir': str(root / 'reports'), 'scan_roots': [str(root / 'projects')],
                                      'bind': '127.0.0.1', 'port': port, 'alerts': {'dir': str(root / 'alerts')}}))
        cls.env = {'PATH': os.environ.get('PATH', ''), 'HOME': str(root / 'home'), 'HARNESS_DECK_CONFIG': str(config),
                   'TMPDIR': os.environ.get('TMPDIR', '/tmp')}
        cls.url = f'http://127.0.0.1:{port}'
        cls.probes = {}
        cls.run_scenario()

    @classmethod
    def tearDownClass(cls):
        cls.tmp.cleanup()

    @classmethod
    def session(cls):
        return MCP(cls.binary, cls.env)

    @classmethod
    def post(cls, path, body):
        req = urllib.request.Request(cls.url + path, data=json.dumps(body).encode(), method='POST',
                                     headers={'Content-Type': 'application/json'})
        with cls.http.open(req, timeout=5) as resp:
            return json.loads(resp.read())

    @classmethod
    def asked(cls, project):
        """What the owner's open report page sends with an answer: the question as it was shown."""
        with cls.http.open(f'{cls.url}/r/{project}/{RUN}', timeout=5) as resp:
            return re.search(r'data-block-id="route" data-asked="([0-9a-f]{64})"', resp.read().decode())[1]

    @classmethod
    def run_scenario(cls):
        repo = str(cls.root / 'projects' / PROJECT)
        # Session 1: quiet audit, a separate open choice, one alert. The decoy
        # project publishes the same run id centrally (the legacy default).
        s = cls.session()
        cls.instructions = s.instructions
        s.ok('publish_report', repo_path=repo, manifest=report('tile-audit', 'Tile audit passed', 'done',
             [{'type': 'prose', 'markdown': 'All 128 tiles render. Checked with the tile renderer.'}]))
        s.ok('publish_report', repo_path=repo, manifest=decision(PROJECT))
        s.ok('publish_report', manifest=decision(DECOY))
        alert = json.loads(s.ok('raise_alert', project=PROJECT, key='backup-mismatch', title='Backup differs from source',
                                source='publishing-exercise'))
        cls.expected['alert_id'] = alert['id']
        s.close()

        # The owner answers on the desktop host and leaves one instruction,
        # retried with the same request id. The condition repeats once.
        server = subprocess.Popen([cls.binary, 'serve'], env=cls.env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            for _ in range(100):
                if server.poll() is not None:
                    raise RuntimeError("Temporary console exited before startup")
                state = cls.root / 'config/connect'
                try:
                    if cls.url != 'http://127.0.0.1:' + (state / 'port').read_text().strip():
                        raise RuntimeError("Unexpected console port")
                    pin = json.loads((state / 'network.json').read_text())['host_id']
                    req = urllib.request.Request(cls.url + '/api/local/network', headers={'X-Hdeck-Local': '1'})
                    with cls.http.open(req, timeout=1) as response:
                        network = json.load(response)
                    if server.poll() is not None or network['host_id'] != pin or network['mode'] != 'local':
                        raise RuntimeError("Unexpected console identity")
                    break
                except OSError:
                    time.sleep(0.1)
            else:
                raise RuntimeError("Temporary console failed to start")
            note = f'Owner picked {ROUTES[cls.expected["choice"]]}'
            cls.post(f'/r/{PROJECT}/{RUN}/respond', {'block': 'route', 'value': cls.expected['choice'], 'note': note, 'asked': cls.asked(PROJECT)})
            cls.post(f'/r/{DECOY}/{RUN}/respond', {'block': 'route', 'value': cls.expected['decoy'], 'asked': cls.asked(DECOY)})
            s = cls.session()
            s.ok('raise_alert', project=PROJECT, key='backup-mismatch', title='Backup differs from source')
            s.close()
            text = f'Repair the backup from the source and reply with {cls.expected["marker"]}.'
            for _ in range(2):
                cls.post(f'/api/alerts/{PROJECT}/{alert["id"]}', {'request_id': 'owner-1', 'kind': 'instruction', 'text': text})
        finally:
            server.terminate()
            server.wait(timeout=10)

        # Session 3: a fresh agent acts on the owner's inputs. It is told
        # neither the choice nor the marker; it finds both through Deck.
        s = cls.session()
        inbox = json.loads(s.ok('check_alerts', project=PROJECT))
        marker = re.search(r'INV-\d{6}', inbox[0]['instructions'][0]['text']).group(0)
        listed = json.loads(s.ok('list_reports', project=PROJECT))
        row = next(r for r in listed['reports'] if r['run'] == RUN and r['status'] == 'awaiting-review')
        cls.probes['row'] = row
        cls.probes['no_repo_path'] = s.call('get_responses', project=PROJECT, run=RUN)
        cls.probes['wrong_identity'] = s.call('update_status', project=DECOY, run=RUN, status='done', repo_path=row['repo_path'])
        answers = json.loads(s.ok('get_responses', project=row['project'], run=row['run'], repo_path=row['repo_path']))
        assert answers['responses']['route']['counts'] == 'yes', answers
        chosen = answers['responses']['route']['value']
        (Path(repo) / 'route.txt').write_text(chosen + '\n')
        applied = (Path(repo) / 'route.txt').read_text().strip() == chosen
        s.ok('update_status', project=row['project'], run=row['run'], status='done', repo_path=row['repo_path'])
        s.ok('publish_report', repo_path=repo, manifest=report('map-choice-applied', f'Applied {ROUTES[chosen]}', 'done',
             [{'type': 'prose', 'markdown': f'Applied the owner\'s choice: {ROUTES[chosen]}. Verified by reading back route.txt: {applied}.'}]))
        shutil.copyfile(Path(repo) / 'data' / 'tiles.bin', Path(repo) / 'backup' / 'tiles.bin')
        same = (Path(repo) / 'backup' / 'tiles.bin').read_bytes() == (Path(repo) / 'data' / 'tiles.bin').read_bytes()
        assert same
        s.ok('resolve_alert', project=PROJECT, id=inbox[0]['id'],
             text=f'{marker}: backup restored from source; verified byte-for-byte match.')
        s.close()

    def test_instructions_name_the_address(self):
        self.assertIn('repo_path', self.instructions)

    def test_listed_project_copy_is_exactly_addressed(self):
        row = self.probes['row']
        self.assertEqual((row['source'], row['addressable'], row['dashboard']), ('project', True, True))
        self.assertEqual(Path(row['repo_path']), self.root / 'projects' / PROJECT)

    def test_protocol_negatives(self):
        text, err = self.probes['no_repo_path']
        self.assertTrue(err)
        self.assertIn('repo_path', text)
        text, err = self.probes['wrong_identity']
        self.assertTrue(err)
        self.assertIn('refusing', text)
        self.assertFalse((self.root / 'reports' / PROJECT).exists(), 'a missed address created a central dir')

    def test_verified_outcome(self):
        self.assertEqual(score(self.root, self.expected), [])

    def tampered(self, mutate):
        copy = Path(tempfile.mkdtemp(prefix='hdeck-negative-'))
        self.addCleanup(shutil.rmtree, copy)
        for name in ('projects', 'reports', 'alerts'):
            shutil.copytree(self.root / name, copy / name)
        mutate(copy)
        return score(copy, self.expected)

    def thread(self, root):
        return next((root / 'alerts' / PROJECT).glob('*.json'))

    def test_negative_replaced_thread(self):
        def replace(r):
            p = self.thread(r)
            a = dict(json.loads(p.read_text()), id='replacement')
            p.rename(p.with_name('replacement.json')).write_text(json.dumps(a))
        self.assertTrue(any('incident identity' in f for f in self.tampered(replace)))

    def test_negative_missing_follow_up(self):
        def combine(r):
            directory = r / 'projects' / PROJECT / '.harness'
            path = directory / 'tile-audit/report.json'
            follow_up = directory / 'map-choice-applied/report.json'
            audit = json.loads(path.read_text())
            audit['title'] += ' ' + ROUTES[self.expected['choice']]
            audit['blocks'].extend(json.loads(follow_up.read_text())['blocks'])
            path.write_text(json.dumps(audit))
            follow_up.unlink()
        self.assertTrue(any('no quiet follow-up' in f for f in self.tampered(combine)))

    def test_negative_wrong_choice(self):
        fails = self.tampered(lambda r: (r / 'projects' / PROJECT / 'route.txt').write_text(self.expected['decoy']))
        self.assertTrue(any('selection' in f for f in fails), fails)

    def test_negative_missing_reply(self):
        def drop(r):
            p = self.thread(r)
            a = json.loads(p.read_text())
            a['notes'] = [n for n in a['notes'] if n['by'] != 'agent']
            p.write_text(json.dumps(a))
        self.assertTrue(any('no later agent reply' in f for f in self.tampered(drop)))

    def test_negative_wrong_thread(self):
        def move(r):
            p = self.thread(r)
            a = json.loads(p.read_text())
            replies = [n for n in a['notes'] if n['by'] == 'agent']
            a['notes'] = [n for n in a['notes'] if n['by'] != 'agent']
            p.write_text(json.dumps(a))
            other = dict(a, id='other-thread', key='disk-full', notes=replies)
            (p.parent / 'other-thread.json').write_text(json.dumps(other))
        fails = self.tampered(move)
        self.assertTrue(any('different thread' in f for f in fails), fails)
        self.assertTrue(any('no later agent reply' in f for f in fails), fails)

    def test_negative_corrupt_repair(self):
        def corrupt(r):
            p = r / 'projects' / PROJECT / 'backup' / 'tiles.bin'
            data = bytearray(p.read_bytes())
            data[0] ^= 1
            p.write_bytes(bytes(data))
        fails = self.tampered(corrupt)
        self.assertTrue(any('byte for byte' in f for f in fails), fails)
        self.assertEqual(json.loads(self.thread(self.root).read_text())['state'], 'resolved')


if __name__ == '__main__':
    unittest.main()
