"""Real-browser test for the Hosts view; stdlib only, no Playwright.

Run: python3 tests/browser_hosts.py
Optional: HDECK_TEST_BINARY=/path/to/hdeck HDECK_BROWSER_PATH=/path/to/chrome

It drives a local headless Chrome/Chromium over the DevTools pipe
(--remote-debugging-pipe). A temp-built harness-deck serves the real shell
and fixture reports; a small proxy in front of it answers /api/local/* with a
synthetic host network (this computer, one reachable peer, one offline peer),
so no real network, Tailscale, helper or peer is ever contacted. Every file,
profile and server lives in temp dirs and is removed afterwards.
"""
import datetime
import fcntl
import http.client
import json
import os
from pathlib import Path
import shutil
import socket
import subprocess
import tempfile
import threading
import time
import unittest
import urllib.parse
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

ROOT = Path(__file__).resolve().parents[1]
CHROME_CANDIDATES = [
    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
    '/Applications/Chromium.app/Contents/MacOS/Chromium',
    '/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser',
]


def find_chrome():
    path = os.environ.get('HDECK_BROWSER_PATH')
    if path:
        return path
    for c in CHROME_CANDIDATES:
        if os.path.exists(c):
            return c
    return shutil.which('google-chrome') or shutil.which('chromium')


def free_port():
    with socket.socket() as s:
        s.bind(('127.0.0.1', 0))
        return s.getsockname()[1]


def seed(root):
    now = datetime.datetime.now(datetime.timezone.utc)
    for i, (project, run, title) in enumerate([('alpha', 'one', 'Local review'), ('zeta', 'two', 'Second local')]):
        d = root / 'reports' / project / run
        d.mkdir(parents=True)
        report = {'schema': 'harness-deck/report@1', 'id': run, 'project': project, 'harness': 'codex',
                  'title': title, 'status': 'awaiting-review', 'kind': 'review',
                  'created': (now - datetime.timedelta(hours=i)).isoformat(),
                  'blocks': [{'type': 'prose', 'title': 'Summary', 'markdown': 'Hello.'}]}
        (d / 'report.json').write_text(json.dumps(report))


# ---------------------------------------------------------------- mock hosts

class Mock:
    """Synthetic /api/local/* state. One lock; the proxy is threaded."""

    def __init__(self, local=True):
        self.lock = threading.Lock()
        self.local = local
        self.requests = []  # (method, path, headers, body)
        self.net = {'mode': 'local', 'share': False, 'hostname': 'desk', 'state': 'ready', 'url': '',
                    'login_url': '', 'error': '', 'helper': True, 'host_id': 'h-self', 'name': 'desk',
                    'peers': [], 'onboarding': True}
        self.peers = [{'id': 'h-lap', 'name': 'laptop', 'url': 'https://laptop.example.ts.net'},
                      {'id': 'h-down', 'name': 'closet', 'url': 'https://closet.example.ts.net'}]
        now = datetime.datetime.now(datetime.timezone.utc).isoformat()
        self.inbox = {
            'h-self': {'host_id': 'h-self', 'name': 'desk',
                       'reports': [{'project': 'alpha', 'run': 'one', 'title': 'Local review', 'created': now,
                                    'harness': 'codex', 'status': 'awaiting-review', 'open_asks': 1}],
                       'alerts': None},
            'h-lap': {'host_id': 'h-lap', 'name': 'laptop',
                      'reports': [{'project': 'beta', 'run': 'b1', 'title': 'Laptop <b>question</b>', 'created': now,
                                   'harness': None, 'status': 'awaiting-review', 'open_asks': 1, 'extra': {'x': 1}},
                                  {'project': 'beta', 'run': 'quiet1', 'title': 'Quiet one', 'created': now,
                                   'status': 'done', 'open_asks': 0},
                                  {'project': '', 'run': 'bad'}],
                      'alerts': [{'project': 'gamma', 'id': 'a1', 'state': 'open', 'severity': 'critical',
                                  'title': 'Build broke', 'count': 3, 'updated': now, 'pending': 0}]},
        }
        self.report = {'host_id': 'h-lap', 'version': 'v1', 'title': 'Laptop <b>question</b>',
                       'text': 'Plain body <img src=x onerror=alert(1)>\nsecond line',
                       'questions': [{'id': 'q1', 'prompt': 'Pick one', 'mode': 'choice', 'options': ['A', 'B']}]}
        self.alert = {'host_id': 'h-lap', 'version': 'av1', 'title': 'Build broke', 'text': 'make test failed',
                      'state': 'open', 'notes': [{'by': 'agent', 'kind': 'comment', 'text': 'looking', 'at': now}]}
        self.first_answer = True
        self.lost_acks = 0

    def state(self):
        n = dict(self.net)
        n['peers'] = list(self.net['peers'])
        return n

    def handle(self, method, path, headers, body):
        with self.lock:
            self.requests.append((method, path, dict(headers), body))
            if not self.local:
                return 404, 'text/plain', 'not found'
            data = {}
            if method == 'POST':
                if headers.get('Content-Type') != 'application/json' or headers.get('X-Hdeck-Local') != '1':
                    return 403, 'text/plain', 'missing local headers'
                try:
                    data = json.loads(body or b'{}')
                except ValueError:
                    return 400, 'text/plain', 'bad json'
            parts = [urllib.parse.unquote(p) for p in path.split('?')[0].split('/')[3:]]  # after /api/local/
            if parts == ['network']:
                if method == 'POST':
                    if data.get('retry_devices'):
                        pass
                    elif data.get('dismiss'):
                        self.net['onboarding'] = False
                    elif data.get('forget'):
                        if self.net['mode'] == 'builtin':
                            return 409, 'text/plain', 'disable the built-in network first'
                    else:
                        self.net.update(mode=data['mode'], share=bool(data.get('share')), onboarding=False)
                        self.net['peers'] = [] if data['mode'] == 'local' else list(self.peers)
                return 200, 'application/json', json.dumps(self.state())
            if parts == ['peers'] and method == 'POST':
                if 'url' in data:
                    host = urllib.parse.urlparse(data['url']).hostname
                    p = {'id': 'h-' + host.split('.')[0], 'name': host.split('.')[0], 'url': data['url']}
                    self.peers.append(p)
                    self.net['peers'].append(p)
                elif 'remove' in data:
                    self.peers = [p for p in self.peers if p['id'] != data['remove']]
                    self.net['peers'] = [p for p in self.net['peers'] if p['id'] != data['remove']]
                return 200, 'application/json', json.dumps(self.state())
            if len(parts) >= 3 and parts[0] == 'hosts':
                hid = parts[1]
                if hid == 'h-down':
                    return 502, 'text/plain', 'peer unreachable'
                if parts[2:] == ['inbox']:
                    if hid not in self.inbox:
                        return 200, 'application/json', json.dumps({'host_id': hid, 'reports': [], 'alerts': []})
                    return 200, 'application/json', json.dumps(self.inbox[hid])
                if parts[2:] == ['reports', 'beta', 'b1']:
                    if method == 'GET':
                        return 200, 'application/json', json.dumps(self.report)
                    if self.first_answer:
                        # Someone else touched it: stale version.
                        self.first_answer = False
                        self.report['version'] = 'v2'
                        return 409, 'text/plain', 'stale'
                    if data.get('version') != self.report['version']:
                        return 409, 'text/plain', 'stale'
                    self.report['questions'] = []
                    self.inbox['h-lap']['reports'][0]['open_asks'] = 0
                    return 200, 'application/json', '{}'
                if parts[2:] == ['alerts', 'gamma', 'a1']:
                    if method == 'GET':
                        return 200, 'application/json', json.dumps(self.alert)
                    if data.get('action') == 'ack':
                        if self.lost_acks > 0:
                            self.lost_acks -= 1
                            return 502, 'text/plain', 'lost confirmation'
                        self.alert['state'] = 'acked'
                        self.inbox['h-lap']['alerts'][0]['state'] = 'acked'
                    elif data.get('action') == '' and data.get('text'):
                        self.alert['notes'].append({'by': 'user', 'kind': 'comment', 'text': data['text'], 'at': ''})
                    return 200, 'application/json', '{}'
                if parts[2:3] == ['reports'] or parts[2:3] == ['alerts']:
                    return 200, 'application/json', json.dumps({'host_id': hid, 'version': 'x', 'title': 'local',
                                                                'text': 'local text', 'questions': []})
            return 404, 'text/plain', 'not found'


def make_proxy(backend_port, mock):
    class Handler(BaseHTTPRequestHandler):
        protocol_version = 'HTTP/1.1'

        def log_message(self, *a):
            pass

        def _send(self, code, ctype, body, extra=()):
            data = body.encode() if isinstance(body, str) else body
            self.send_response(code)
            self.send_header('Content-Type', ctype)
            self.send_header('Content-Length', str(len(data)))
            self.send_header('Cache-Control', 'no-store')
            for k, v in extra:
                self.send_header(k, v)
            self.end_headers()
            self.wfile.write(data)

        def _do(self):
            n = int(self.headers.get('Content-Length') or 0)
            body = self.rfile.read(n) if n else b''
            if self.path.startswith('/api/local/'):
                code, ctype, out = mock.handle(self.command, self.path, self.headers, body)
                return self._send(code, ctype, out)
            if self.path.startswith('/events'):
                return self._send(204, 'text/plain', '')
            conn = http.client.HTTPConnection('127.0.0.1', backend_port, timeout=10)
            headers = {k: v for k, v in self.headers.items() if k.lower() not in ('host', 'connection', 'accept-encoding')}
            headers['Host'] = f'127.0.0.1:{backend_port}'
            conn.request(self.command, self.path, body=body or None, headers=headers)
            r = conn.getresponse()
            data = r.read()
            extra = [(k, v) for k, v in r.getheaders()
                     if k.lower() not in ('content-length', 'content-type', 'transfer-encoding', 'connection', 'cache-control')]
            conn.close()
            self._send(r.status, r.getheader('Content-Type') or 'application/octet-stream', data, extra)

        do_GET = do_POST = do_DELETE = _do

    srv = ThreadingHTTPServer(('127.0.0.1', 0), Handler)
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    return srv


# ---------------------------------------------------------------- CDP (pipe)

class Chrome:
    def __init__(self, path, profile):
        to_chrome_r, to_chrome_w = os.pipe()
        from_chrome_r, from_chrome_w = os.pipe()
        # Park the child ends on high fds so dup2 onto 3/4 can't clobber them.
        a = fcntl.fcntl(to_chrome_r, fcntl.F_DUPFD, 100)
        b = fcntl.fcntl(from_chrome_w, fcntl.F_DUPFD, 100)
        os.close(to_chrome_r)
        os.close(from_chrome_w)

        def child():
            os.dup2(a, 3)
            os.dup2(b, 4)

        self.proc = subprocess.Popen(
            [path, '--headless=new', '--remote-debugging-pipe', f'--user-data-dir={profile}', '--no-first-run',
             '--no-default-browser-check', '--disable-gpu', '--disable-extensions', '--disable-sync',
             '--disable-background-networking', '--disable-component-update', '--metrics-recording-only',
             '--password-store=basic', '--use-mock-keychain', 'about:blank'],
            preexec_fn=child, close_fds=False, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        os.close(a)
        os.close(b)
        self.w = to_chrome_w
        self.r = from_chrome_r
        self.buf = b''
        self.next_id = 0
        self.events = []

    def _read_msg(self, deadline):
        while b'\0' not in self.buf:
            if time.time() > deadline:
                raise TimeoutError('no CDP message')
            chunk = os.read(self.r, 1 << 16)
            if not chunk:
                raise RuntimeError('chrome closed the pipe')
            self.buf += chunk
        msg, self.buf = self.buf.split(b'\0', 1)
        return json.loads(msg)

    def send(self, method, params=None, session=None, timeout=20):
        self.next_id += 1
        mid = self.next_id
        msg = {'id': mid, 'method': method, 'params': params or {}}
        if session:
            msg['sessionId'] = session
        os.write(self.w, json.dumps(msg).encode() + b'\0')
        deadline = time.time() + timeout
        while True:
            m = self._read_msg(deadline)
            if m.get('id') == mid:
                if 'error' in m:
                    raise RuntimeError(f'{method}: {m["error"]}')
                return m.get('result', {})
            self.events.append(m)

    def close(self):
        try:
            self.send('Browser.close', timeout=5)
        except Exception:
            pass
        try:
            self.proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            self.proc.kill()
            self.proc.wait()
        for fd in (self.w, self.r):
            try:
                os.close(fd)
            except OSError:
                pass


class Page:
    def __init__(self, chrome):
        self.c = chrome
        tid = chrome.send('Target.createTarget', {'url': 'about:blank'})['targetId']
        self.s = chrome.send('Target.attachToTarget', {'targetId': tid, 'flatten': True})['sessionId']
        for m in ('Page.enable', 'Runtime.enable', 'Network.enable'):
            self.cmd(m)
        # Confirms are accepted (and counted) so destructive steps can be checked.
        self.cmd('Page.addScriptToEvaluateOnNewDocument', {'source':
            'window.__confirms = []; window.confirm = function (m) { window.__confirms.push(String(m)); return true; };'})

    def cmd(self, method, params=None):
        return self.c.send(method, params, session=self.s)

    def errors(self):
        out = []
        for e in self.c.events:
            if e.get('sessionId') == self.s and e.get('method') == 'Runtime.exceptionThrown':
                d = e['params']['exceptionDetails']
                out.append((d.get('exception') or {}).get('description') or d.get('text'))
        return out

    def goto(self, url):
        self.cmd('Page.navigate', {'url': url})

    def js(self, expr):
        r = self.cmd('Runtime.evaluate', {'expression': expr, 'awaitPromise': True, 'returnByValue': True})
        if 'exceptionDetails' in r:
            raise AssertionError('JS error: ' + json.dumps(r['exceptionDetails'])[:500])
        return r['result'].get('value')

    def wait(self, expr, timeout=8, msg=None):
        deadline = time.time() + timeout
        last = None
        while time.time() < deadline:
            try:
                last = self.js(expr)
                if last:
                    return last
            except AssertionError:
                pass
            time.sleep(0.05)
        raise AssertionError(msg or f'timed out waiting for: {expr} (last={last!r})')

    def click(self, selector):
        self.wait(f'!!document.querySelector({json.dumps(selector)})', msg=f'missing {selector}')
        self.js(f'document.querySelector({json.dumps(selector)}).click()')

    def type(self, selector, text):
        self.js(f'document.querySelector({json.dumps(selector)}).focus()')
        self.cmd('Input.insertText', {'text': text})


# ---------------------------------------------------------------- tests

class HostsBrowserTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.chrome_path = find_chrome()
        if not cls.chrome_path:
            raise unittest.SkipTest('no local Chrome/Chromium; set HDECK_BROWSER_PATH')
        cls.build = tempfile.TemporaryDirectory(prefix='hdeck-hosts-build-')
        cls.binary = os.environ.get('HDECK_TEST_BINARY') or str(Path(cls.build.name) / 'hdeck')
        if not os.environ.get('HDECK_TEST_BINARY'):
            subprocess.run(['go', 'build', '-o', cls.binary, './cmd/harness-deck'], cwd=ROOT, check=True)

    @classmethod
    def tearDownClass(cls):
        cls.build.cleanup()

    def start(self, local=True, width=1280, height=900):
        self.tmp = tempfile.TemporaryDirectory(prefix='hdeck-hosts-')
        self.addCleanup(self.tmp.cleanup)
        root = Path(self.tmp.name)
        seed(root)
        port = free_port()
        cfg = root / 'config.json'
        cfg.write_text(json.dumps({'central_dir': str(root / 'reports'), 'bind': '127.0.0.1', 'port': port}))
        env = {**os.environ, 'HARNESS_DECK_CONFIG': str(cfg), 'HOME': str(root)}
        self.server = subprocess.Popen([self.binary, 'serve'], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        self.addCleanup(self._stop_server)
        for _ in range(200):
            try:
                urllib.request.urlopen(f'http://127.0.0.1:{port}/api/reports', timeout=1).close()
                break
            except OSError:
                if self.server.poll() is not None:
                    self.fail('fixture server exited')
                time.sleep(.05)
        self.mock = Mock(local=local)
        self.proxy = make_proxy(port, self.mock)
        self.addCleanup(self.proxy.server_close)
        self.addCleanup(self.proxy.shutdown)
        self.url = f'http://127.0.0.1:{self.proxy.server_address[1]}'
        self.chrome = Chrome(self.chrome_path, str(root / 'profile'))
        self.addCleanup(self.chrome.close)
        self.p = Page(self.chrome)
        self.p.cmd('Emulation.setDeviceMetricsOverride', {'width': width, 'height': height, 'deviceScaleFactor': 1,
                                                          'mobile': width < 600})
        # No external fonts in an isolated run.
        self.p.cmd('Network.setBlockedURLs', {'urls': ['*fonts.googleapis.com*', '*fonts.gstatic.com*']})
        return self.p

    def _stop_server(self):
        self.server.terminate()
        try:
            self.server.wait(timeout=5)
        except subprocess.TimeoutExpired:
            self.server.kill()
            self.server.wait()

    def tearDown(self):
        if hasattr(self, 'p'):
            self.assertEqual(self.p.errors(), [], 'uncaught page errors')

    def posts(self, path_part):
        with self.mock.lock:
            return [r for r in self.mock.requests if r[0] == 'POST' and path_part in r[1]]

    def test_remote_clients_never_see_hosts(self):
        p = self.start(local=False)
        p.goto(self.url + '/?v=hosts')
        p.wait("document.querySelectorAll('#view-inbox .inbox-item').length === 2")
        time.sleep(1)  # let the network probe settle
        self.assertFalse(p.js("!!document.querySelector('.view-tab[data-view=\"hosts\"]')"))
        self.assertFalse(p.js("!!document.querySelector('.hx-discover')"))
        self.assertTrue(p.js("!document.getElementById('view-inbox').hidden"))
        self.assertFalse(p.js("location.search.includes('v=hosts')"))

    def test_device_retry(self):
        p = self.start()
        with self.mock.lock:
            self.mock.net.update(mode='builtin-devices', share=True, onboarding=False, state='error',
                                 self_id='lab', tailnet='home.ts.net', phone='mobile', reader='desktop')
        p.goto(self.url + '/?v=hosts')
        p.wait("!!document.querySelector('[data-hx-action=apply-net]')")
        p.click('[data-hx-action=apply-net]')
        for _ in range(100):
            if self.posts('/api/local/network'):
                break
            time.sleep(.05)
        body = json.loads(self.posts('/api/local/network')[-1][3])
        self.assertEqual(body, {'retry_devices': True})

    def test_device_access(self):
        p = self.start(width=390, height=844)
        with self.mock.lock:
            self.mock.net.update(mode='builtin-devices', share=True, onboarding=False,
                                 local_id='lab', local_tailnet='home.ts.net',
                                 candidates=[dict(id='mobile', name='phone.home.ts.net', ip='100.64.0.2')])
        p.goto(self.url + '/?v=hosts')
        p.wait("!!document.querySelector('[data-hx-device=phone]')")
        p.click('.hx-conn summary')
        self.assertFalse(p.js("!!document.querySelector('[data-hx-action=forget]')"))
        p.js("window.confirm = () => true")
        p.js("var sel = document.querySelector('[data-hx-device=phone]'); sel.value = 'mobile'; sel.dispatchEvent(new Event('change', {bubbles:true})); true")
        p.click('[data-hx-action=apply-net]')
        p.wait("document.querySelector('[data-hx-action=apply-net]').disabled")
        for _ in range(100):
            if self.posts('/api/local/network'):
                break
            time.sleep(.05)
        body = json.loads(self.posts('/api/local/network')[-1][3])
        self.assertEqual(body, dict(mode='builtin-devices', hostname='desk', share=True, self_id='lab',
                                    tailnet='home.ts.net', phone='mobile', reader='', target=''))

    def test_hosts_flow(self):
        p = self.start()
        p.goto(self.url + '/')
        # Default inbox is unchanged; discovery is a dismissible note, not a modal.
        p.wait("document.querySelectorAll('#view-inbox .inbox-item').length === 2")
        p.wait("!!document.querySelector('#view-inbox .hx-discover')")
        self.assertEqual(p.js("document.querySelector('.view-tab[data-view=\"hosts\"]').textContent"), 'hosts · new')
        self.assertFalse(p.js("!!document.querySelector('[aria-modal]')"))
        self.assertTrue(p.js("!document.getElementById('view-inbox').hidden"))

        # Onboarding → choose "use my Tailscale", share, apply.
        p.click('.hx-discover [data-hx-action="go-hosts"]')
        p.wait("!document.getElementById('view-hosts').hidden && !!document.querySelector('#view-hosts .hx-onboard')")
        p.click('#view-hosts .hx-choice[data-mode="system"]')
        p.wait("document.querySelector('#view-hosts input[name=\"hx-mode\"][value=\"system\"]').checked")
        p.click('#hx-share')
        p.wait("!document.querySelector('#view-hosts [data-hx-action=\"apply-net\"]').disabled")
        p.click('#view-hosts [data-hx-action="apply-net"]')
        p.wait("!document.querySelector('#view-hosts .hx-onboard') && !document.querySelector('.hx-discover')")
        body = json.loads(self.posts('/api/local/network')[-1][3])
        self.assertEqual(body, {'mode': 'system', 'share': True, 'hostname': 'desk'})
        self.assertTrue(p.js("window.__confirms.some(m => /Share this computer/.test(m))"))

        # Three independent hosts: two answer, one is offline and says so.
        p.wait("document.querySelectorAll('#view-hosts .hx-host').length === 3")
        p.wait("document.querySelectorAll('#view-hosts .hx-item').length === 3", msg='unified inbox rows')
        p.wait("/closet/.test(document.querySelector('#view-hosts .hx-host-problem').textContent)")
        titles = p.js("[...document.querySelectorAll('#view-hosts .hx-title')].map(n => n.textContent)")
        self.assertIn('Laptop <b>question</b>', titles)  # markup from a host stays text
        self.assertIn('Local review', titles)
        self.assertIn('Build broke', titles)
        self.assertNotIn('Quiet one', titles)
        self.assertFalse(p.js("!!document.querySelector('#view-hosts .hx-title b')"))
        self.assertEqual(p.js("document.querySelector('.view-tab[data-view=\"hosts\"]').textContent"), 'hosts (3)')

        # Quiet toggle and host/project filters.
        p.click('#hx-filter-quiet')
        p.wait("[...document.querySelectorAll('#view-hosts .hx-title')].some(n => n.textContent === 'Quiet one')")
        p.click('#hx-filter-quiet')
        p.js("var s = document.getElementById('hx-filter-host'); s.value = 'h-lap'; s.dispatchEvent(new Event('change', {bubbles: true}))")
        p.wait("document.querySelectorAll('#view-hosts .hx-item').length === 2")
        p.js("var s = document.getElementById('hx-filter-project'); s.value = 'gamma'; s.dispatchEvent(new Event('change', {bubbles: true}))")
        p.wait("document.querySelectorAll('#view-hosts .hx-item').length === 1")
        p.js("var s = document.getElementById('hx-filter-project'); s.value = ''; s.dispatchEvent(new Event('change', {bubbles: true}))")
        p.wait("document.querySelectorAll('#view-hosts .hx-item').length === 2")

        # Open the laptop report: plain text body, one question.
        p.js("[...document.querySelectorAll('#view-hosts .hx-row')].find(r => /Laptop/.test(r.textContent)).click()")
        p.wait("!!document.querySelector('#view-hosts .hx-detail .hx-q')")
        self.assertTrue(p.js("/onerror=alert/.test(document.querySelector('#view-hosts .hx-text').textContent)"))
        self.assertFalse(p.js("!!document.querySelector('#view-hosts .hx-text img')"))
        p.js("document.querySelector('#view-hosts .hx-q input[type=radio][value=\"B\"]').click()")
        p.type('#view-hosts .hx-note', 'ship it')
        # A live refresh rebuilds every view: the draft, focus and caret survive.
        p.js("window.HarnessDeck.reload()")
        p.wait("document.querySelectorAll('#view-inbox .inbox-item').length === 2")
        time.sleep(0.2)
        self.assertTrue(p.js("document.querySelector('#view-hosts .hx-q input[value=\"B\"]').checked"))
        self.assertEqual(p.js("document.querySelector('#view-hosts .hx-note').value"), 'ship it')
        self.assertTrue(p.js("document.activeElement === document.querySelector('#view-hosts .hx-note')"))
        self.assertEqual(p.js("document.activeElement.selectionStart"), 7)

        # First send is stale (409): reloaded, nothing applied, draft kept.
        p.click('#view-hosts .hx-q [data-hx-action="answer"]')
        p.wait("/changed on laptop/.test(document.querySelector('#view-hosts .hx-detail .hx-notice').textContent)")
        self.assertTrue(p.js("document.querySelector('#view-hosts .hx-q input[value=\"B\"]').checked"))
        p.click('#view-hosts .hx-q [data-hx-action="answer"]')
        p.wait("/laptop confirmed/.test(document.querySelector('#view-hosts .hx-detail .hx-notice').textContent)")
        p.wait("/nothing left to answer/.test(document.querySelector('#view-hosts .hx-detail').textContent)")
        answers = [(r[2], json.loads(r[3])) for r in self.posts('/hosts/h-lap/reports/beta/b1')]
        self.assertEqual(len(answers), 2)
        for headers, b in answers:
            self.assertEqual(headers.get('X-Hdeck-Local'), '1')
            self.assertEqual(headers.get('Content-Type'), 'application/json')
            self.assertEqual((b['host_id'], b['block'], b['value'], b['note']), ('h-lap', 'q1', 'B', 'ship it'))
            self.assertTrue(b['request_id'])
        self.assertEqual([b['version'] for _, b in answers], ['v1', 'v2'])
        self.assertNotEqual(answers[0][1]['request_id'], answers[1][1]['request_id'])

        # Alert: explicit ack, then a note.
        p.js("[...document.querySelectorAll('#view-hosts .hx-row')].find(r => /Build broke/.test(r.textContent)).click()")
        p.wait("!!document.querySelector('#view-hosts .hx-detail [data-act=\"ack\"]')")
        self.assertTrue(p.js("/looking/.test(document.querySelector('#view-hosts .hx-detail .al-thread').textContent)"))
        # Unconfirmed retries keep the same id until a new revision is reviewed.
        self.mock.lost_acks = 2
        for _ in range(2):
            p.click('#view-hosts .hx-detail [data-act="ack"]')
            p.wait("/not confirmed/.test(document.querySelector('#view-hosts .hx-detail .hx-notice').textContent)")
        retries = [json.loads(r[3]) for r in self.posts('/hosts/h-lap/alerts/gamma/a1')]
        self.assertEqual(len(retries), 2)
        self.assertEqual(retries[0]['request_id'], retries[1]['request_id'])
        self.mock.alert['version'] = 'av2'
        for _ in range(2):
            p.js("[...document.querySelectorAll('#view-hosts .hx-row')].find(r => /Build broke/.test(r.textContent)).click()")
        p.wait("!!document.querySelector('#view-hosts .hx-detail [data-act=ack]:enabled')")
        p.click('#view-hosts .hx-detail [data-act="ack"]')
        p.wait("!document.querySelector('#view-hosts .hx-detail [data-act=\"ack\"]') && !!document.querySelector('#view-hosts .hx-detail [data-act=\"resolve\"]')")
        ack = json.loads(self.posts('/hosts/h-lap/alerts/gamma/a1')[-1][3])
        self.assertEqual((ack['action'], ack['kind'], ack['host_id'], ack['version']), ('ack', 'comment', 'h-lap', 'av2'))
        self.assertNotEqual(ack['request_id'], retries[0]['request_id'])

        # Offline: banner, actions disabled, nothing sent.
        before = len(self.posts('/api/local/'))
        p.cmd('Network.emulateNetworkConditions', {'offline': True, 'latency': 0, 'downloadThroughput': -1, 'uploadThroughput': -1})
        p.wait("/you are offline/.test(document.getElementById('view-hosts').textContent)")
        p.wait("document.querySelector('#view-hosts .hx-detail [data-act=\"resolve\"]').disabled")
        p.js("document.querySelector('#view-hosts .hx-detail [data-act=\"resolve\"]').click()")
        time.sleep(0.2)
        self.assertEqual(len(self.posts('/api/local/')), before)
        p.cmd('Network.emulateNetworkConditions', {'offline': False, 'latency': 0, 'downloadThroughput': -1, 'uploadThroughput': -1})
        p.wait("!/you are offline/.test(document.getElementById('view-hosts').textContent)")

        # Add and forget a peer (forget asks first).
        # Reconnecting refetches every host; let that settle before typing.
        p.wait("!document.querySelector('#view-hosts .hx-dot.busy')")
        time.sleep(0.3)
        p.type('#hx-peer-url', 'https://studio.example.ts.net')
        p.wait("document.getElementById('hx-peer-url').value === 'https://studio.example.ts.net'")
        p.js("document.querySelector('#view-hosts .hx-add-peer').requestSubmit()")
        p.wait("[...document.querySelectorAll('#view-hosts .hx-peer-name')].some(n => n.textContent === 'studio')")
        self.assertEqual(json.loads(self.posts('/api/local/peers')[-1][3]), {'url': 'https://studio.example.ts.net'})
        p.wait("document.querySelectorAll('#view-hosts .hx-host').length === 4")
        p.click('#view-hosts [data-hx-action="remove-peer"][data-peer="h-studio"]')
        p.wait("![...document.querySelectorAll('#view-hosts .hx-peer-name')].some(n => n.textContent === 'studio')")
        self.assertTrue(p.js("window.__confirms.some(m => /Forget studio/.test(m))"))

        # Back to local-only: remote hosts go away, after a confirm.
        p.click('#view-hosts input[name="hx-mode"][value="local"]')
        p.click('#view-hosts [data-hx-action="apply-net"]')
        p.wait("document.querySelectorAll('#view-hosts .hx-host').length === 1")
        self.assertTrue(p.js("window.__confirms.some(m => /this computer only/i.test(m))"))
        self.assertEqual(json.loads(self.posts('/api/local/network')[-1][3])['mode'], 'local')

        # The service worker never caches the local or remote host APIs.
        sw = (ROOT / 'internal/assets/service-worker.js').read_text()
        self.assertIn("path.startsWith('/api/local/')", sw)
        self.assertIn("path.startsWith('/api/v1/')", sw)

    def test_direct_link_and_phone_layout(self):
        p = self.start(width=390, height=844)
        with self.mock.lock:
            self.mock.net.update(mode='system', onboarding=False, peers=list(self.mock.peers))
        p.goto(self.url + '/?v=hosts')
        p.wait("!document.getElementById('view-hosts').hidden")
        p.wait("document.querySelectorAll('#view-hosts .hx-item').length === 3")
        self.assertFalse(p.js("!!document.querySelector('.hx-discover')"))
        overflow = p.js("(() => { var v = document.getElementById('view-hosts'); return v.scrollWidth - v.clientWidth; })()")
        self.assertLessEqual(overflow, 1, 'hosts view overflows a phone-width viewport')
        # Keyboard jump works too.
        p.js("document.querySelector('.view-tab[data-view=\"inbox\"]').click()")
        p.wait("!document.getElementById('view-inbox').hidden")
        p.js("document.activeElement.blur()")
        for key in ('g', 'm'):
            p.cmd('Input.dispatchKeyEvent', {'type': 'keyDown', 'key': key, 'text': key})
            p.cmd('Input.dispatchKeyEvent', {'type': 'keyUp', 'key': key})
        p.wait("!document.getElementById('view-hosts').hidden", msg='g m should open hosts')


if __name__ == '__main__':
    unittest.main(verbosity=2)
