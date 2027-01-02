"""Real-browser keyboard regression suite; no frontend build or runtime deps.

Run: python -m pip install -r tests/requirements.txt
     python -m playwright install chromium
     python tests/browser.py
Optional: HDECK_TEST_BINARY=/path/to/hdeck HDECK_BROWSER_PATH=/path/to/browser
          HDECK_TEST_BROWSER=webkit or firefox (default: chromium)
Fixtures, config, responses, browser state and the server all live in temp dirs.
"""
import datetime
import json
import os
import re
from pathlib import Path
import socket
import subprocess
import tempfile
import time
import unittest
import urllib.request

from playwright.sync_api import expect, sync_playwright

ROOT = Path(__file__).resolve().parents[1]


def seed(root):
    now = datetime.datetime.now(datetime.timezone.utc)
    rows = [
        ('zeta', 'newest', 'Keyboard navigation review', 1),
        ('alpha', 'middle', 'Migration readiness audit', 3),
        ('zeta', 'older', 'Renderer improvements', 0),
        ('alpha', 'oldest', 'Choose the rollout strategy', 2),
    ]
    for i, (project, run, title, asks) in enumerate(rows):
        directory = root / 'reports' / project / run
        directory.mkdir(parents=True)
        blocks = [{'type': 'prose', 'title': 'Summary', 'markdown': 'Review the **keyboard** workflow.\n\nUse j/k and Enter.'}]
        for n in range(asks):
            blocks.append({'type': 'ask', 'id': f'ask-{n}', 'title': f'Review choice {n+1}',
                           'prompt': 'Which approach?', 'mode': 'choice', 'options': ['Incremental rollout', 'Full rollout']})
        report = {'schema': 'harness-deck/report@1', 'id': run, 'project': project,
                  'harness': 'codex', 'title': title, 'status': 'awaiting-review', 'kind': 'review',
                  'created': (now - datetime.timedelta(hours=i)).isoformat(), 'blocks': blocks}
        (directory / 'report.json').write_text(json.dumps(report))
        docs = root / 'projects' / project / '.docs' / 'ai'
        docs.mkdir(parents=True, exist_ok=True)
        (docs / 'current-state.md').write_text('# Current state\n\nReady for review.\n')
        (docs / 'roadmap.md').write_text('# Roadmap\n\n- Preserve keyboard workflows\n')


class BrowserTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.build_dir = tempfile.TemporaryDirectory(prefix='hdeck-build-')
        cls.binary = os.environ.get('HDECK_TEST_BINARY', str(Path(cls.build_dir.name) / 'hdeck'))
        if not os.environ.get('HDECK_TEST_BINARY'):
            subprocess.run(['go', 'build', '-o', cls.binary, './cmd/harness-deck'], cwd=ROOT, check=True)
        cls.playwright = sync_playwright().start()
        options = {}
        if os.environ.get('HDECK_BROWSER_PATH'):
            options['executable_path'] = os.environ['HDECK_BROWSER_PATH']
        engine = os.environ.get('HDECK_TEST_BROWSER', 'chromium')
        if engine not in ('chromium', 'webkit', 'firefox'):
            raise ValueError(f'Unsupported HDECK_TEST_BROWSER: {engine}')
        cls.browser = getattr(cls.playwright, engine).launch(**options)

    @classmethod
    def tearDownClass(cls):
        cls.browser.close()
        cls.playwright.stop()
        cls.build_dir.cleanup()

    def start_server(self, root):
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            port = sock.getsockname()[1]
        config = {'central_dir': str(root / 'reports'), 'scan_roots': [str(root / 'projects')],
                  'bind': '127.0.0.1', 'port': port}
        path = root / 'config.json'
        path.write_text(json.dumps(config))
        server = subprocess.Popen([self.binary, 'serve'], env={**os.environ, 'HARNESS_DECK_CONFIG': str(path), 'HOME': str(root)},
                                  stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        self.addCleanup(self.stop_server, server)
        url = f'http://127.0.0.1:{port}'
        for _ in range(150):
            try:
                with urllib.request.urlopen(url + '/api/reports', timeout=1):
                    return server, url
            except OSError:
                if server.poll() is not None:
                    self.fail('Fixture server exited before startup')
                time.sleep(.05)
        self.fail('Fixture server never became ready')

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory(prefix='hdeck-browser-')
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        seed(self.root)
        for manifest in (self.root / 'reports').glob('*/*/report.json'):
            result = subprocess.run([self.binary, 'validate', str(manifest)], capture_output=True, text=True)
            self.assertEqual(result.returncode, 0, result.stderr)
        self.server, self.url = self.start_server(self.root)
        self.context = self.browser.new_context(viewport={'width': 1440, 'height': 960}, color_scheme='dark',
                                               reduced_motion='reduce', service_workers='block')
        self.addCleanup(self.context.close)
        # A local/offline app must also work without Google Fonts.
        self.context.route('https://fonts.googleapis.com/**', lambda route: route.abort())
        self.context.route('https://fonts.gstatic.com/**', lambda route: route.abort())
        self.page = self.context.new_page()
        self.errors = []
        self.page.on('pageerror', lambda error: self.errors.append(str(error)))
        # Wait for DOM readiness, then assert dashboard content below rather
        # than waiting on unrelated resource completion.
        self.page.goto(self.url, wait_until='domcontentloaded')
        expect(self.page.locator('#view-inbox .inbox-item')).to_have_count(4)

    def notification_tap(self, path, mode='open', other='https://other.invalid/'):
        # Run the shipped push and click handlers with synthetic Clients.
        # No service worker registration, notification permission or delivery.
        source = self.context.request.get(self.url + '/service-worker.js').text()
        events = self.page.evaluate("""async ([path, mode, other]) => {
            const handlers = {}, events = [];
            let notification, pending;
            const client = {
                url: location.href,
                async navigate(url) {
                    events.push(['navigate', url]);
                    if (mode === 'closed') throw Error('client closed');
                    return {focus: async () => events.push(['focus'])};
                }
            };
            const foreign = {url: other, navigate: () => events.push(['foreign'])};
            const self = {
                location,
                addEventListener: (name, fn) => handlers[name] = fn,
                registration: {showNotification: async (_, options) => { notification = options; }},
                clients: {
                    matchAll: async () => mode === 'cold' ? [] : [foreign, client],
                    openWindow: async url => events.push(['open', url])
                }
            };
            """ + source + """
            const waitUntil = promise => { pending = promise; };
            handlers.push({data: {json: () => ({url: path})}, waitUntil});
            await pending;
            notification.close = () => events.push(['close']);
            handlers.notificationclick({notification, waitUntil});
            await pending;
            return events;
        }""", [path, mode, other])
        self.assertEqual(events[0], ['close'])
        dest = events[1][1]
        expected = [['open', dest]] if mode == 'cold' else [['navigate', dest]]
        if mode != 'cold':
            expected.append(['focus'] if mode == 'open' else ['open', dest])
        self.assertEqual(events[1:], expected)
        return dest

    def test_notification_routes(self):
        for path in ('/', '/alerts', '/agents', '/r/alpha/middle', '/r/alpha/middle#sec-2',
                     '/r/a%2Fb%20+%25/one%3F%23%2F?block=x+%2B%2F%23%26'):
            self.assertEqual(self.notification_tap(path, 'closed'), path)
        for bad in ('//other.invalid/r/p/r', 'https://other.invalid/alerts', 'javascript:void(0)',
                    '/r/p/%2e%2e', '/r/a/b/close', '/r/a/b?block=%zz', '/r/a/b?block=1&block=2',
                    '/alerts?project=p&id=..', '/alerts?project=p', '/api/reports', '/\\other.invalid', 11):
            self.assertEqual(self.notification_tap(bad), '/')

    def test_notification_report(self):
        directory = self.root / 'reports/alpha/middle'
        manifest = directory / 'report.json'
        report = json.loads(manifest.read_text())
        block = 'choose +/#&'
        decision = {'type': 'decision', 'id': block, 'prompt': 'Choose a path',
                    'a': {'tag': 'A', 'title': 'Incremental'}, 'b': {'tag': 'B', 'title': 'Full'}}
        report['blocks'].insert(1, decision)
        manifest.write_text(json.dumps(report))
        path = '/r/alpha/middle?block=choose+%2B%2F%23%26'
        peer = self.root / 'peer'
        seed(peer)
        peer_manifest = peer / 'reports/alpha/middle/report.json'
        peer_manifest.write_bytes(manifest.read_bytes())
        _, other = self.start_server(peer)
        destination = self.notification_tap(path, 'cold')
        self.assertEqual(destination, path)
        # Republish before navigation. The original section now holds a different ask.
        report['blocks'].append(report['blocks'].pop(1))
        manifest.write_text(json.dumps(report))
        writes = []
        self.page.on('request', lambda req: writes.append(req.url) if req.method != 'GET' else None)
        self.page.goto(self.url + destination)
        target = self.page.locator('#sec-5')
        expect(target).to_be_focused()
        expect(self.page.locator('.ask-focused')).to_have_id('sec-5')
        expect(target).to_be_in_viewport()
        answers = directory / 'responses.json'
        self.assertFalse(answers.exists())
        later = (datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(minutes=1)).strftime('%Y-%m-%dT%H:%M:%SZ')
        saved = json.dumps({'run': 'middle', 'project': 'alpha', 'responses': {block: {'block': block, 'value': 'B', 'at': later}}})
        answers.write_text(saved)
        destination = self.notification_tap(path, other=other)
        self.assertEqual(destination, path)
        self.page.goto(self.url + destination)
        expect(target.locator('.ask-answered')).to_contain_text('B')
        expect(target).to_be_focused()
        expect(self.page.locator('.ask-focused')).to_have_count(0)
        report['blocks'].pop()
        manifest.write_text(json.dumps(report))
        self.page.reload()
        expect(self.page.locator('.ask-controls')).to_have_count(3)
        expect(self.page.locator('.ask-focused')).to_have_count(0)
        self.assertEqual(answers.read_text(), saved)
        self.assertFalse(list(peer.rglob('responses.json')))
        self.assertEqual(writes, [])

    def test_notification_offline(self):
        # Exercise the real worker, including stale entries from older builds.
        context = self.browser.new_context(service_workers='allow')
        self.addCleanup(context.close)
        context.route('https://fonts.googleapis.com/**', lambda route: route.abort())
        context.route('https://fonts.gstatic.com/**', lambda route: route.abort())
        page = context.new_page()
        page.goto(self.url)
        page.evaluate("navigator.serviceWorker.ready.then(() => true)")
        page.wait_for_function("!!navigator.serviceWorker.controller")
        targets = ['/r/alpha/middle?block=ask-0', '/alerts?project=alpha&id=same', '/api/alerts?live=1']
        page.evaluate("""async targets => {
            const cache = await caches.open('old-notification-fixture');
            for (const path of targets) await cache.put(path, new Response('stale content'));
        }""", targets)
        response = page.goto(self.url + targets[0])
        self.assertTrue(response.from_service_worker)
        expect(page.locator('.ask-controls').first).to_be_visible()
        self.stop_server(self.server)
        for path in targets + ['/r/zeta/newest?block=missing']:
            response = page.goto(self.url + path)
            self.assertTrue(response.from_service_worker)
            self.assertEqual(response.status, 503)
            expect(page.locator('body')).to_contain_text('This item is unavailable')
            expect(page.locator('.ask-controls, .al-card')).to_have_count(0)
        self.assertFalse(list(self.root.rglob('responses.json')))

    def test_notification_alert(self):
        alerts = self.root / '.harness/alerts'

        def seed_alert(project, item, state, year):
            directory = alerts / project
            directory.mkdir(parents=True, exist_ok=True)
            (directory / (item + '.json')).write_text(json.dumps({
                'schema': 'harness-deck/alert@1', 'project': project, 'id': item,
                'title': project + ' incident', 'state': state, 'severity': 'warning',
                'updated': f'{year}-01-01T00:00:00Z', 'notes': [{'text': 'Check ' + project}]
            }))

        seed_alert('alpha', 'same', 'resolved', 2024)
        seed_alert('zeta', 'same', 'open', 2025)
        for i in range(21):
            seed_alert('alpha', f'newer-{i}', 'resolved', 2026)

        def snapshot():
            return {f: f.read_bytes() for f in alerts.glob('*/*.json')}

        before = snapshot()
        writes = []
        self.page.on('request', lambda req: writes.append(req.url) if req.method != 'GET' else None)
        for project, state in [('alpha', 'resolved'), ('zeta', 'open'), ('missing', None)]:
            path = '/alerts?project=' + project + '&id=same'
            destination = self.notification_tap(path)
            self.assertEqual(destination, path)
            self.page.goto(self.url + destination)
            card = self.page.locator('#view-alerts .al-card')
            if state:
                expect(card).to_have_count(1)
                expect(card.locator('.al-state')).to_contain_text(state)
                expect(card.locator('.al-note-text')).to_have_text('Check ' + project)
                if project == 'alpha':
                    self.page.locator('.view-tab[data-view=inbox]').click()
                self.page.locator('.view-tab[data-view=alerts]').click()
                expect(self.page).to_have_url(self.url + '/alerts')
                expect(self.page.locator('#view-alerts')).to_contain_text('zeta incident')
                expect(self.page.locator('.al-resolved-list .al-card')).to_have_count(20)
            else:
                expect(self.page.locator('#view-alerts')).to_contain_text('unavailable')
                expect(card).to_have_count(0)
        self.page.get_by_role('link', name='all alerts').click()
        expect(self.page.locator('.al-resolved-list .al-card')).to_have_count(20)

        # Complete a stale linked request after a newer, successful tab refresh.
        # A coincident watcher tick would mask a missing initial refresh.
        self.page.route('**/events', lambda route: route.abort())
        pending = []
        self.page.route('**/api/alerts?live=1', lambda route: pending.append(route))
        for view in ('alerts', 'inbox'):
            with self.page.expect_request('**/api/alerts?live=1'):
                self.page.goto(self.url + '/alerts?project=alpha&id=same')
            expect(self.page.locator('#view-alerts')).to_contain_text('Loading alert')
            self.page.locator(f'.view-tab[data-view={view}]').click()
            tab = self.page.locator('.view-tab[data-view=alerts]')
            expect(tab).to_contain_text('(1)')
            with self.page.expect_event('requestfinished', predicate=lambda req: req.url.endswith('/api/alerts?live=1')):
                pending.pop(0).fulfill(status=503, body='Unavailable')
            self.page.evaluate("() => new Promise(requestAnimationFrame)")
            expect(tab).to_contain_text('(1)')
            expect(self.page.locator('#view-' + view)).to_be_visible()
            expect(self.page.locator('#view-alerts')).to_contain_text('zeta incident')
        self.assertEqual(snapshot(), before)
        self.assertFalse(list((self.root / 'reports').rglob('responses.json')))
        self.assertEqual(writes, [])

    def test_hosts_round_trip(self):
        # Exercise the actual loopback console and versioned peer API, not a mock.
        self.page.goto(self.url + '/?v=hosts', wait_until='domcontentloaded')
        hosts = self.page.locator('#view-hosts')
        expect(hosts).to_be_visible()
        hosts.get_by_text('Keyboard navigation review', exact=True).click()
        hosts.get_by_text('Incremental rollout', exact=True).click()
        hosts.get_by_role('button', name='send answer').click()
        expect(hosts.locator('.hx-detail')).to_contain_text('confirmed')
        response = json.loads((self.root / 'reports/zeta/newest/responses.json').read_text())
        self.assertEqual(response['responses']['ask-0']['value'], 'Incremental rollout')

    def test_hosts_same_item_survives_peer_restart(self):
        # Two real stores, deliberately identical project, run and block IDs.
        # Replace only discovery and the private network hop with loopback.
        laptop = self.root / 'laptop'
        seed(laptop)
        peer, address = self.start_server(laptop)
        with urllib.request.urlopen(address + '/api/local/network') as response:
            peer_id = json.load(response)['host_id']
        with urllib.request.urlopen(self.url + '/api/local/network') as response:
            network = json.load(response)
        network.update(mode='system', name='homelab', onboarding=False,
                       peers=[{'id': peer_id, 'name': 'laptop', 'url': 'https://laptop.example.ts.net'}])

        def forward(route):
            if peer.poll() is not None:
                route.fulfill(status=502, body='peer unavailable')
                return
            req = route.request
            headers = {'Origin': address, 'X-Hdeck-Local': '1', 'Content-Type': 'application/json'}
            route.fulfill(response=self.context.request.fetch(
                address + req.url[len(self.url):], method=req.method, headers=headers, data=req.post_data_buffer))

        self.page.route('**/api/local/network', lambda route: route.fulfill(json=network))
        self.page.route(f'**/api/local/hosts/{peer_id}/**', forward)
        self.page.goto(self.url + '/?v=hosts', wait_until='domcontentloaded')
        rows = self.page.locator('.hx-row').filter(has_text='Keyboard navigation review')
        expect(rows).to_have_count(2)
        remote = rows.filter(has_text='laptop')
        remote.click()
        detail = self.page.locator('.hx-detail')
        send = detail.get_by_role('button', name='send answer')
        detail.get_by_text('Full rollout', exact=True).click()
        expect(send).to_be_enabled()
        self.stop_server(peer)
        refresh = self.page.get_by_role('button', name='Refresh every host')
        refresh.click()
        expect(self.page.locator('.hx-host.st-offline')).to_contain_text('laptop')
        expect(send).to_be_disabled()
        rows.filter(has_text='homelab').click()
        choice = detail.get_by_role('radio', name='Full rollout')
        expect(choice).to_be_checked(checked=False)
        detail.get_by_text('Incremental rollout', exact=True).click()
        send.click()
        expect(detail).to_contain_text('homelab confirmed it.')
        response = Path('reports/zeta/newest/responses.json')
        self.assertFalse((laptop / response).exists())

        peer, address = self.start_server(laptop)
        refresh.click()
        expect(self.page.locator('.hx-host.st-ok')).to_have_count(2)
        expect(remote).to_have_count(1)
        remote.click()
        expect(choice).to_be_checked()
        self.assertFalse((laptop / response).exists())
        send.click()
        expect(detail).to_contain_text('laptop confirmed it.')
        # The confirmation starts follow-up detail and inbox reads. Drain
        # their loopback routes before disposing the request context.
        self.page.unroute_all(behavior='wait')
        for root, choice in [(self.root, 'Incremental rollout'), (laptop, 'Full rollout')]:
            answers = json.loads((root / response).read_text())['responses']
            self.assertEqual(answers['ask-0']['value'], choice)

    def test_project_status_layout(self):
        # A remote author's date can be ahead of the viewer's calendar day.
        board = self.root / 'projects/alpha/.docs/ai/STATUS.md'
        board.write_text('# Atlas\nAs of 2099-01-01\n## Release\n### [now] Offline maps\n'
                         f'> {"x" * 110}\n## Needs you\n- Choose the default region\n')
        older = self.root / 'projects/zeta'
        (older / '.git/logs').mkdir(parents=True)
        (older / '.git/logs/HEAD').touch()
        (older / '.docs/ai/STATUS.md').write_text('# Zeta\nAs of 2001-01-01\n## Plans\n### [next] Route preview\n')
        self.page.emulate_media(color_scheme='light')
        self.page.goto(self.url + '/?v=projects', wait_until='domcontentloaded')
        expect(self.page.locator('.sb-row-age').filter(has_text='dated ahead of today')).to_have_count(1)
        expect(self.page.locator('.sb-meta .sb-flag.warn')).to_be_visible()
        expect(self.page.locator('.sb-card.sb-now')).to_contain_text('Offline maps')
        expect(self.page.locator('.view-tab[data-view="hosts"]')).to_be_visible()
        for width in (1440, 768, 390, 320):
            self.page.set_viewport_size({'width': width, 'height': 844})
            self.assertLessEqual(self.page.evaluate('document.documentElement.scrollWidth'), width)
            for item in self.page.locator('.sb-row, .sb-meta, .sb-card, .sb-list').all():
                self.assertTrue(item.evaluate('el => el.scrollWidth <= el.clientWidth'))

    def tearDown(self):
        self.assertEqual(self.errors, [], 'Uncaught browser errors')

    def stop_server(self, server):
        if server.poll() is not None:
            return
        server.terminate()
        try:
            server.wait(timeout=5)
        except subprocess.TimeoutExpired:
            server.kill()
            server.wait()

    def keys(self, *keys):
        for key in keys:
            self.page.keyboard.press(key)

    def normal(self):
        self.page.evaluate('document.activeElement.blur()')
        expect(self.page.locator('#status')).to_have_attribute('data-vim-mode', 'NORMAL')

    def focused(self):
        return self.page.locator('#view-inbox .inbox-item.focused .title').inner_text()

    def report(self, project='alpha', run='middle'):
        self.page.goto(self.url + f'/r/{project}/{run}')
        expect(self.page.locator('h1')).to_be_visible()
        expect(self.page.locator('.block-fallback')).to_have_count(0)
        self.page.wait_for_timeout(450)  # a new page takes no answer by key at first

    def rewrite_blocks(self, blocks):
        path = self.root / 'reports' / 'alpha' / 'middle' / 'report.json'
        report = json.loads(path.read_text())
        report['blocks'] = blocks
        path.write_text(json.dumps(report))
        self.report()

    def test_identity_and_navigation_chords(self):
        expect(self.page).to_have_title('(6) harness-deck')
        self.keys('g', 'p')
        expect(self.page.locator('#view-projects')).to_be_visible()
        self.keys('g', 'l')
        expect(self.page.locator('#view-activity .activity-row')).to_have_count(4)
        self.keys(']', '[', '{', '}')  # no section targets on the activity view
        self.keys('g', 'i')
        expect(self.page.locator('#view-inbox .inbox-item')).to_have_count(4)
        self.keys(':')
        self.page.locator('#vim-prompt input').fill('projects')
        self.keys('Enter')
        expect(self.page.locator('#view-projects')).to_be_visible()

    def test_cursor_follows_every_sort_and_opens_visible_report(self):
        for _ in range(3):
            self.page.locator('.sort-toggle').click()
            self.normal()
            titles = self.page.locator('#view-inbox .inbox-item .title').all_text_contents()
            self.keys('G')
            self.assertEqual(self.focused(), titles[-1])
            self.keys('k')
            self.assertEqual(self.focused(), titles[-2])
            self.keys('j')
            self.assertEqual(self.focused(), titles[-1])
        expected = self.page.locator('#view-inbox .inbox-item.focused').get_attribute('data-url')
        self.keys('Enter')
        expect(self.page).to_have_url(self.url + expected)

    def test_cursor_survives_reload_and_live_update(self):
        self.keys('j')
        selected = self.focused()
        self.page.reload()
        expect(self.page.locator('.inbox-item.focused .title')).to_have_text(selected)
        # A server-side change triggers the real SSE watcher, not a mocked reload.
        path = self.root / 'reports' / 'zeta' / 'older' / 'report.json'
        report = json.loads(path.read_text())
        report['title'] = 'Live update received'
        path.write_text(json.dumps(report))
        expect(self.page.locator('#view-inbox .title', has_text='Live update received')).to_be_visible(timeout=10000)
        self.assertEqual(self.focused(), selected)

    def test_native_control_focus_survives_refresh(self):
        button = self.page.locator('.sort-toggle')
        button.focus()
        self.page.evaluate('HarnessDeck.reload()')
        expect(button).to_be_focused()
        self.keys('Enter')
        expect(button).to_have_text('sort: asks')
        expect(button).to_be_focused()
        link = self.page.locator('#view-inbox .inbox-item .title').first
        link.focus()
        self.page.evaluate('HarnessDeck.reload()')
        expect(link).to_be_focused()

    def test_native_link_activation_does_not_open_cursor(self):
        link = self.page.locator('#view-inbox .inbox-item .title').nth(2)
        link.focus()
        self.keys('Enter')
        expect(self.page).to_have_url(self.url + '/r/zeta/older')

    def test_archive_restore_and_close(self):
        self.keys('a')
        expect(self.page.locator('#view-inbox .inbox-item')).to_have_count(3)
        self.keys('g', 'a')
        expect(self.page.locator('#view-inbox .inbox-item')).to_have_count(1)
        self.keys('a')
        expect(self.page.locator('#view-inbox .inbox-item')).to_have_count(0)
        self.keys('g', 'i', 'j', 'j', 'x')
        expect(self.page.locator('#view-inbox .inbox-item')).to_have_count(3)

    def test_delete_requires_confirmation(self):
        self.page.once('dialog', lambda dialog: dialog.dismiss())
        self.keys('d', 'd')
        expect(self.page.locator('#view-inbox .inbox-item')).to_have_count(4)
        self.page.once('dialog', lambda dialog: dialog.accept())
        self.keys('d', 'd')
        expect(self.page.locator('#view-inbox .inbox-item')).to_have_count(3)

    def test_pins_tree_and_digit_jump(self):
        self.keys('p')
        expect(self.page.locator('.pinned-tree .row')).to_have_count(1)
        self.keys('Space', 'e')
        expect(self.page.locator('.tree-active')).to_have_count(1)
        self.keys('j', 'k')
        expect(self.page.locator('.tree-active')).to_be_focused()
        self.keys('Escape', '2')
        expect(self.page).to_have_url(self.url + '/r/zeta/newest')
        self.page.wait_for_load_state()  # no key is heard before
        self.keys('g', 'x')
        expect(self.page.locator('#hd-pin-btn')).to_have_attribute('data-pinned', 'false')
        # g x unpins; it must never fall through to the report's x (close).
        self.assertEqual(json.loads((self.root / 'reports/zeta/newest/report.json').read_text())['status'], 'awaiting-review')
        self.keys('q')
        expect(self.page).to_have_url(self.url + '/')

    def test_tree_focus_can_be_toggled_off_with_space_e(self):
        self.keys('Space', 'e')
        expect(self.page.locator('.tree-active')).to_be_focused()
        self.keys('Space', 'e')
        expect(self.page.locator('.tree-active')).to_have_count(0)
        self.assertFalse(self.page.evaluate('HDTree.isFocused()'))

    def test_tree_focus_ring_skips_saved_searches(self):
        # Space-e outlines only the lists j/k walk (pinned + reports), never
        # the SAVED section that renders first in the sidebar.
        self.page.evaluate("HDSaved.add('Migration', 'Migration')")
        self.keys('p')
        expect(self.page.locator('.saved-tree .row')).to_have_count(1)
        expect(self.page.locator('.pinned-tree .row')).to_have_count(1)
        self.keys('Space', 'e')
        expect(self.page.locator('.tree-active')).to_be_focused()
        expect(self.page.locator('.reports-tree')).to_have_class('tree reports-tree tree-focused')
        expect(self.page.locator('.pinned-tree')).to_have_class('tree pinned-tree tree-focused')
        expect(self.page.locator('.saved-tree')).to_have_class('tree saved-tree')
        self.keys('Space', 'e')
        expect(self.page.locator('.tree.tree-focused')).to_have_count(0)

    def test_space_leader_from_focused_control_does_not_activate_it(self):
        sort = self.page.locator('.sort-toggle')
        sort.focus()
        # Tab keeps its native behavior and cancels the incomplete chord.
        self.keys('Space', 'Tab', 's')
        expect(self.page.get_by_role('dialog', name='Settings')).to_have_count(0)
        expect(sort).to_have_text('sort: recent')
        sort.focus()
        self.keys('Space', 's')
        expect(self.page.get_by_role('dialog', name='Settings')).to_be_visible()
        expect(sort).to_have_text('sort: recent')
        self.keys('Escape')
        expect(sort).to_be_focused()
        self.keys('Space', 't')
        expect(self.page.locator('html')).to_have_attribute('data-theme', 'dark')
        expect(sort).to_have_text('sort: recent')
        self.keys('Space', 'e')
        expect(self.page.locator('.tree-active')).to_be_focused()
        self.keys('Space', 'e')
        expect(self.page.locator('.tree-active')).to_have_count(0)
        expect(sort).to_be_focused()
        self.keys('Enter')
        expect(sort).to_have_text('sort: asks')

        link = self.page.locator('#view-inbox .inbox-item .title').first
        link.focus()
        self.keys('Space', 't')
        expect(self.page.locator('html')).to_have_attribute('data-theme', 'light')
        expect(self.page).to_have_url(self.url + '/')

        self.page.evaluate('''() => document.querySelector('#content').insertAdjacentHTML(
            'beforeend', '<details id="qa-details"><summary>Example</summary>Content</details>')''')
        details = self.page.locator('#qa-details')
        summary = details.locator('summary')
        summary.focus()
        self.keys('Space', 's')
        expect(self.page.get_by_role('dialog', name='Settings')).to_be_visible()
        self.assertIsNone(details.get_attribute('open'))
        self.keys('Escape')
        expect(summary).to_be_focused()
        self.keys('Enter')
        expect(details).to_have_attribute('open', '')

    def test_space_remains_native_in_editable_controls_and_dialogs(self):
        # Exercise controls outside overlays as well as the real settings UI.
        self.page.evaluate('''() => {
            const host = document.querySelector('#content');
            host.insertAdjacentHTML('beforeend',
                '<input id="qa-input"><textarea id="qa-textarea"></textarea>' +
                '<select id="qa-select"><option>one</option><option>two</option></select>' +
                '<div id="qa-editable" contenteditable="true"></div>');
        }''')
        for selector in ['#qa-input', '#qa-textarea', '#qa-editable']:
            with self.subTest(selector=selector):
                field = self.page.locator(selector)
                field.focus()
                self.page.keyboard.type(' s')
                if selector == '#qa-editable':
                    expect(field).to_have_text(' s')
                else:
                    expect(field).to_have_value(' s')
                expect(self.page.get_by_role('dialog', name='Settings')).to_have_count(0)
        select = self.page.locator('#qa-select')
        select.focus()
        self.keys('Space', 's', 'Escape')
        expect(self.page.get_by_role('dialog', name='Settings')).to_have_count(0)
        self.normal()
        self.keys('Space', 's')
        light = self.page.get_by_role('dialog', name='Settings').get_by_role('button', name='light')
        light.focus()
        self.keys('Space')
        expect(self.page.locator('html')).to_have_attribute('data-theme', 'light')
        self.keys('Escape')

    def test_pointer_opened_dialogs_restore_their_launcher(self):
        # HTMLElement.click() does not focus the button, matching Safari's
        # pointer behavior even when this suite runs on Chromium.
        for label in ['Settings', 'Search reports']:
            with self.subTest(label=label):
                self.normal()
                trigger = self.page.get_by_role('button', name=label, exact=True)
                trigger.evaluate('(node) => node.click()')
                expect(self.page.get_by_role('dialog', name=label, exact=True)).to_be_visible()
                self.keys('Escape')
                expect(trigger).to_be_focused()
        self.page.set_viewport_size({'width': 393, 'height': 852})
        self.normal()
        menu = self.page.get_by_role('button', name='Toggle navigation')
        menu.evaluate('(node) => node.click()')
        expect(self.page.locator('.sidebar')).to_have_attribute('role', 'dialog')
        self.keys('Escape')
        expect(menu).to_be_focused()

    def test_dialog_restore_handles_keyboard_and_removed_invokers(self):
        trigger = self.page.get_by_role('button', name='Settings', exact=True)
        trigger.focus()
        expect(trigger).to_be_focused()
        self.keys('Control+k')
        dialog = self.page.get_by_role('dialog', name='Search reports')
        expect(dialog).to_be_visible()
        self.keys('Escape')
        # Search intentionally dismisses autocomplete before its dialog.
        if dialog.is_visible():
            expect(self.page.locator('.search-suggest')).not_to_be_visible()
            self.keys('Escape')
        expect(dialog).not_to_be_visible()
        expect(trigger).to_be_focused()

        # The same search may be renamed and its button replaced while the
        # palette is open; restore the replacement by its stable query.
        self.page.evaluate("HDSaved.add('Migration', 'Migration')")
        saved = self.page.get_by_role('button', name='Migration', exact=True)
        saved.evaluate('(node) => node.click()')
        expect(self.page.get_by_role('dialog', name='Search reports')).to_be_visible()
        self.page.evaluate('''() => {
            const searches = HDSaved.list();
            searches[0].name = 'Renamed';
            localStorage.setItem('harness-deck:saved-searches', JSON.stringify(searches));
            window.dispatchEvent(new CustomEvent('hd:saved-changed'));
        }''')
        self.keys('Escape')
        replacement = self.page.get_by_role('button', name='Renamed', exact=True)
        expect(replacement).to_be_focused()

        # If the saved search was actually deleted, focus a visible fallback.
        replacement.evaluate('(node) => node.click()')
        expect(self.page.get_by_role('dialog', name='Search reports')).to_be_visible()
        self.page.evaluate("HDSaved.remove('Migration')")
        self.keys('Escape')
        expect(self.page.locator('#content')).to_be_focused()

    def test_mobile_saved_search_close_uses_visible_fallback(self):
        self.page.evaluate("HDSaved.add('Migration', 'Migration')")
        self.page.set_viewport_size({'width': 393, 'height': 852})
        menu = self.page.get_by_role('button', name='Toggle navigation')
        menu.click()
        self.page.get_by_role('button', name='Migration', exact=True).click()
        expect(self.page.get_by_role('dialog', name='Search reports')).to_be_visible()
        expect(menu).to_have_attribute('aria-expanded', 'false')
        self.keys('Escape')
        expect(self.page.locator('#content')).to_be_focused()

    def test_overlays_trap_focus_restore_and_block_actions(self):
        trigger = self.page.get_by_role('button', name='Settings', exact=True)
        trigger.click()
        modal = self.page.get_by_role('dialog', name='Settings', exact=True)
        expect(modal).to_be_visible()
        close = modal.get_by_role('button', name='Close settings')
        expect(close).to_be_focused()
        self.keys('x', 'a', 'p', 'g', 'p')
        expect(self.page.locator('#view-inbox .inbox-item')).to_have_count(4)
        expect(self.page.locator('#view-projects')).not_to_be_visible()
        self.keys('Shift+Tab')
        self.assertTrue(modal.evaluate('(node) => node.contains(document.activeElement)'))
        self.keys('Tab')
        expect(close).to_be_focused()
        self.keys('Escape')
        expect(modal).not_to_be_visible()
        expect(trigger).to_be_focused()
        self.normal()
        self.keys('?')
        expect(self.page.get_by_role('dialog', name='Keyboard shortcuts')).to_be_visible()
        self.keys('x', 'a', 'Escape')
        expect(self.page.locator('#view-inbox .inbox-item')).to_have_count(4)

    def test_select_and_inputs_do_not_trigger_global_shortcuts(self):
        self.keys('Space', 's')
        select = self.page.get_by_label('Destination type')
        select.focus()
        self.keys('x', 'a', 'p', 'Space')
        expect(self.page.locator('#view-inbox .inbox-item')).to_have_count(4)
        self.page.get_by_label('Destination name').fill('xap jk')
        expect(self.page.get_by_label('Destination name')).to_have_value('xap jk')
        self.keys('Escape')
        expect(self.page.get_by_role('dialog')).not_to_be_visible()

    def test_theme_cycle_and_persistence(self):
        self.keys('Space', 't')
        expect(self.page.locator('html')).to_have_attribute('data-theme', 'dark')
        self.keys('Space', 't')
        expect(self.page.locator('html')).to_have_attribute('data-theme', 'light')
        self.page.reload()
        expect(self.page.locator('html')).to_have_attribute('data-theme', 'light')
        self.keys('Space', 't')
        self.assertIsNone(self.page.locator('html').get_attribute('data-theme'))

    def test_search_keyboard_and_native_button(self):
        trigger = self.page.get_by_role('button', name='Search reports', exact=True)
        trigger.click()
        field = self.page.get_by_role('textbox', name='Search reports')
        expect(field).to_be_focused()
        field.fill('Migration')
        expect(self.page.locator('.search-row')).to_have_count(1)
        self.page.once('dialog', lambda dialog: dialog.accept('Migrations'))
        self.keys('Control+s')
        expect(self.page.locator('.search-status')).to_have_text('saved ✓')
        self.keys('Escape')
        expect(trigger).to_be_focused()
        saved = self.page.get_by_role('button', name='Migrations', exact=True)
        saved.focus()
        self.keys('Enter')
        expect(field).to_have_value('Migration')
        self.keys('Escape')
        expect(saved).to_be_focused()
        self.normal()
        self.keys('Control+k')
        field.fill('Migration')
        expect(self.page.locator('.search-row')).to_have_count(1)
        self.keys('Enter')
        expect(self.page).to_have_url(self.url + '/r/alpha/middle')

    def test_search_failure_does_not_retry_forever(self):
        requests = []
        def fail(route):
            requests.append(route.request.url)
            route.fulfill(status=503, body='unavailable')
        self.page.route('**/api/search?q=*', fail)
        self.keys('Control+k')
        self.page.get_by_role('textbox', name='Search reports').fill('Migration')
        expect(self.page.locator('.search-status')).to_have_text('search failed')
        self.page.wait_for_timeout(450)
        self.assertEqual(len(requests), 1)
        self.keys('Escape')
        expect(self.page.locator('#search-palette')).not_to_be_visible()

    def test_search_discards_stale_response_after_clear(self):
        self.page.evaluate('''() => {
            const original = window.fetch;
            window.fetch = (url, options) => String(url).includes('/api/search?q=slow')
                ? new Promise(resolve => setTimeout(() => resolve(new Response(JSON.stringify({matches: [{project:'stale', run:'stale', title:'Stale result'}]}))), 400))
                : original(url, options);
        }''')
        self.keys('Control+k')
        field = self.page.get_by_role('textbox', name='Search reports')
        field.fill('slow')
        self.page.wait_for_timeout(180)
        field.fill('')
        self.page.wait_for_timeout(500)
        expect(self.page.locator('.search-row')).to_have_count(0)
        expect(self.page.locator('.search-status')).to_have_text('')

    def test_report_choice_navigation_and_submission(self):
        self.report()
        expect(self.page.locator('.ask-focused')).to_have_id('sec-2')
        self.keys('Tab')
        expect(self.page.locator('.ask-focused')).to_have_id('sec-3')
        self.keys('Shift+Tab', 'l', 'Enter')
        expect(self.page.locator('#sec-2 .ask-answered')).to_be_visible()
        responses = json.loads((self.root / 'reports/alpha/middle/responses.json').read_text())
        self.assertIn('Full rollout', json.dumps(responses))
        expect(self.page.locator('.ask-focused')).to_have_id('sec-3')
        self.page.wait_for_timeout(450)
        self.keys('1')
        expect(self.page.locator('#sec-3 .ask-answered')).to_be_visible()

    def test_report_text_input_escape_and_submit(self):
        self.rewrite_blocks([{'type': 'ask', 'id': 'text', 'title': 'Name', 'prompt': 'Enter a name', 'mode': 'text'}])
        self.keys('i')
        field = self.page.locator('.ask-text-input')
        expect(field).to_be_focused()
        field.fill('x a p j k')
        self.keys('Escape')
        expect(self.page.locator('#status')).to_have_attribute('data-vim-mode', 'NORMAL')
        self.keys('l', 'Enter')
        expect(self.page.locator('.ask-answered')).to_contain_text('x a p j k')

    def test_report_help_blocks_actions(self):
        self.report('zeta', 'older')
        self.keys('?')
        expect(self.page.get_by_role('dialog', name='Keyboard shortcuts')).to_be_visible()
        self.keys('x', 'a', 'p', '1', 'Tab')
        expect(self.page).to_have_url(self.url + '/r/zeta/older')
        self.keys('Escape')
        expect(self.page.get_by_role('dialog')).not_to_be_visible()

    def test_report_g_archive_is_navigation_not_mutation(self):
        self.report('zeta', 'older')
        self.keys('g', 'a')
        expect(self.page).to_have_url(self.url + '/')
        self.assertFalse(json.loads((self.root / 'reports/zeta/older/report.json').read_text()).get('archived', False))

    def test_yesno_approval_decision_and_multi_answers(self):
        cases = [
            ({'type': 'ask', 'id': 'yesno', 'prompt': 'Continue?', 'mode': 'yesno'}, ['y'], 'yes'),
            ({'type': 'approval', 'id': 'approval', 'prompt': 'Approve changes?'}, ['n'], 'changes-requested'),
            ({'type': 'decision', 'id': 'decision', 'prompt': 'Choose a path',
              'a': {'tag': 'A', 'title': 'Incremental'}, 'b': {'tag': 'B', 'title': 'Full'}}, ['2'], 'B'),
            ({'type': 'ask', 'id': 'multi', 'prompt': 'Choose components', 'mode': 'multi',
              'options': ['UI', 'Keyboard', 'Docs']}, ['1', '2', 'Enter'], 'Keyboard'),
        ]
        for block, keys, value in cases:
            with self.subTest(block=block['type']):
                self.rewrite_blocks([block])
                self.keys(*keys)
                expect(self.page.locator('.ask-answered')).to_contain_text(value)

    def test_answer_keys_never_guess(self):
        # N once recorded "Yes, deploy now", because of the "no" in "now".
        sent = []
        self.page.on('request', lambda r: sent.append(r.post_data_json['value']) if r.url.endswith('/respond') else None)
        for options, key, value in ((['Yes, deploy now', 'No'], 'n', 'No'), (['Yes, deploy now', 'Not yet'], 'n', None),
                                    (['Yesterday', 'Today'], 'y', None), (['No', 'no'], 'n', None)):
            with self.subTest(options=options, key=key):
                sent.clear()
                self.rewrite_blocks([{'type': 'ask', 'id': 'go', 'prompt': 'Deploy?', 'mode': 'choice', 'options': options}])
                self.keys(key)
                if value:
                    expect(self.page.locator('.ask-answered')).to_contain_text(value)
                self.page.wait_for_timeout(200)
                self.assertEqual(sent, [value] if value else [])
        self.rewrite_blocks([{'type': 'decision', 'id': 'path', 'prompt': 'Choose a path',
                              'a': {'tag': 'A', 'title': 'Ship now'}, 'b': {'tag': 'B', 'title': 'Yes, later'}}])
        sent.clear()
        self.keys('n', 'y')
        self.page.wait_for_timeout(200)
        self.assertEqual(sent, [])

    def watch_answers(self, blocks):
        # Shows a report with these blocks and no answers, and returns a list of what is sent.
        if not hasattr(self, 'sent'):
            self.sent = []
            self.page.on('request', lambda r: self.sent.append((r.post_data_json['block'], r.post_data_json['value'], r.post_data_json['note'])) if r.url.endswith('/respond') else None)
        (self.root / 'reports/alpha/middle/responses.json').unlink(missing_ok=True)
        self.rewrite_blocks(blocks)
        self.sent.clear()

    def approvals(self, *between):
        return [{'type': 'approval', 'id': 'production', 'prompt': 'Approve production?'}, *between,
                {'type': 'approval', 'id': 'staging', 'prompt': 'Approve staging?'}, *between,
                {'type': 'approval', 'id': 'deletion', 'prompt': 'Approve deletion?'}]

    FILLER = {'type': 'prose', 'markdown': '\n\n'.join(f'Needle line {n}.' for n in range(80))}

    def assert_answered(self, *answer):
        expect(self.page.locator(f'[data-block-id="{answer[0]}"] .ask-answered')).to_contain_text(answer[1])
        self.assertEqual(self.sent, [answer])

    def assert_not_answered(self):
        self.page.wait_for_timeout(200)
        self.assertEqual(self.sent, [])

    def armed(self, block):
        expect(self.page.locator('.panel.ask-focused')).to_have_attribute('data-block-id', block)

    def test_answer_keys_follow_the_note_that_was_written(self):
        # Y once approved the first question, or the next one, and not the one with the note.
        for between in ((), (self.FILLER,)):
            for leave in ('Escape', 'Tab'):
                with self.subTest(leave=leave, apart=bool(between)):
                    self.watch_answers(self.approvals(*between))
                    note = self.page.locator('[data-block-id="staging"] .hd-note')
                    note.scroll_into_view_if_needed()
                    note.click()
                    self.page.keyboard.type('Staging only')
                    self.keys(leave)
                    expect(self.page.locator('#status')).to_have_attribute('data-vim-mode', 'NORMAL')
                    self.armed('staging')
                    self.keys('y')
                    self.page.wait_for_timeout(100)
                    if not self.sent:  # its buttons were not in view
                        self.keys('y')
                    self.assert_answered('staging', 'approved', 'Staging only')
        self.watch_answers(self.approvals())
        self.page.locator('[data-block-id="staging"] .hd-note').click()
        self.keys('Tab')  # nothing is written, so this goes on
        self.armed('deletion')

    def test_answer_keys_answer_only_what_is_in_view(self):
        for key, value in (('y', 'approved'), ('Enter', 'approved'), ('2', 'changes-requested')):
            with self.subTest(key=key):
                # Another question is in view, so the keys go there first.
                self.watch_answers(self.approvals(self.FILLER))
                self.keys('G', key)
                self.assert_not_answered()
                self.armed('deletion')
                self.keys(key)
                self.assert_answered('deletion', value, '')
                # No question is in view, so the page goes back to the one that is asked.
                self.watch_answers(self.approvals(self.FILLER))
                self.page.evaluate('window.scrollTo(0, 900)')
                self.keys(key)
                self.assert_not_answered()
                expect(self.page.locator('[data-block-id="production"] .ask-controls')).to_be_in_viewport(ratio=1)
                self.keys(key)
                self.assert_answered('production', value, '')
        # The keys go there also if the question that they leave has no such answer, or is answered.
        for key, value in (('y', 'approved'), ('n', 'changes-requested')):
            with self.subTest(no_such_answer=key):
                self.watch_answers([{'type': 'ask', 'id': 'pick', 'mode': 'choice', 'prompt': 'Which?', 'options': ['One', 'Two']}, self.FILLER, *self.approvals()])
                self.keys('G', key)
                self.assert_not_answered()
                self.armed('production')
                self.keys(key)
                self.assert_answered('production', value, '')
        # A button behind the header or the status bar is not in view.
        for edge in ('header', 'status bar'):
            with self.subTest(edge=edge):
                self.watch_answers([self.FILLER, *self.approvals(self.FILLER)])
                self.page.evaluate('''edge => {
                    const button = document.querySelector('[data-block-id="production"] .hd-respond').getBoundingClientRect();
                    const to = edge === 'header' ? HDDom.chromeHeight() - button.height + 1 : document.getElementById('status').getBoundingClientRect().top - 1;
                    window.scrollBy(0, button.top - to);
                }''', edge)
                self.keys('y')
                self.assert_not_answered()
                self.keys('y')
                self.assert_answered('production', 'approved', '')
        # Nor is a tick that has the focus.
        self.watch_answers([{'type': 'ask', 'id': 'pick', 'mode': 'multi', 'prompt': 'Which?', 'options': ['One', 'Two']}, self.FILLER])
        box = self.page.locator('.hd-check').first
        box.check()
        box.focus()
        self.page.evaluate('window.scrollBy(0, 900)')
        self.keys('Space')
        expect(box).to_be_checked()
        expect(box).to_be_in_viewport(ratio=1)
        self.keys('Space')
        expect(box).not_to_be_checked()
        # Nor is an option whose last words are not.
        self.page.set_viewport_size({'width': 390, 'height': 560})
        self.watch_answers([self.FILLER, {'type': 'ask', 'id': 'pick', 'mode': 'choice', 'prompt': 'Which?', 'options': ['Deploy this ' + 'to every region ' * 24 + 'except production', 'No']}, self.FILLER])
        option = self.page.locator('.hd-respond').first
        option.evaluate('''e => window.scrollBy(0, e.getBoundingClientRect().bottom - 40 - document.getElementById('status').getBoundingClientRect().top)''')
        self.keys('1')
        self.assert_not_answered()
        expect(option).to_be_in_viewport(ratio=1)
        self.keys('1')
        expect(self.page.locator('.ask-answered')).to_contain_text('except production')
        # Nor is the last of many options.
        options = [f'Option {n}' for n in range(1, 10)]
        self.page.set_viewport_size({'width': 390, 'height': 500})
        for mode in ('choice', 'multi'):
            with self.subTest(mode=mode):
                self.watch_answers([{'type': 'ask', 'id': 'pick', 'mode': mode, 'prompt': 'Which?', 'options': options}, self.FILLER])
                self.keys('9')
                self.assert_not_answered()
                self.assertEqual(self.page.locator('.hd-check:checked').count(), 0)
                self.keys('9')
                if mode == 'multi':
                    expect(self.page.locator('.hd-check').last).to_be_checked()
                    self.keys('Enter')
                    self.page.wait_for_timeout(100)
                    if not self.sent:
                        self.keys('Enter')
                expect(self.page.locator('.ask-answered')).to_contain_text('Option 9')
        # A long name without spaces is shown as a whole.
        for mode in ('choice', 'multi'):
            with self.subTest(long=mode):
                long = 'deployment-' + 'x' * 90 + '-production'
                self.watch_answers([{'type': 'ask', 'id': 'pick', 'mode': mode, 'prompt': 'Which?', 'options': [long, 'other']}])
                self.assertLessEqual(self.page.evaluate('''() => {
                    const e = document.querySelector('.hd-checkbox, .hd-respond');
                    return Math.max(e.getBoundingClientRect().right - e.closest('.panel').getBoundingClientRect().right, e.scrollWidth - e.clientWidth);
                }'''), 0)

    def test_answer_keys_stay_with_a_question_that_is_partly_in_view(self):
        # Its buttons are under the edge and those of another question are in view.
        staging = self.page.locator('[data-block-id="staging"]')
        for size in ((1440, 900), (390, 700), (320, 256)):
            for how in ('click', 'focus', 'press')[:3 if size[1] > 300 else 2]:  # in the last one no button fits
                with self.subTest(size=size, how=how):
                    self.page.set_viewport_size({'width': size[0], 'height': size[1]})
                    self.watch_answers([self.FILLER, *self.approvals(), self.FILLER])
                    self.page.evaluate('''() => {
                        const button = document.querySelector('[data-block-id="staging"] .hd-respond').getBoundingClientRect();
                        window.scrollBy(0, button.top + 12 - document.getElementById('status').getBoundingClientRect().top);
                    }''')
                    if how == 'click':
                        staging.evaluate('e => e.click()')
                    elif how == 'focus':
                        staging.locator('.hd-respond').first.evaluate('e => e.focus({ preventScroll: true })')
                    for n in range(3):
                        if self.sent:
                            break
                        if how == 'press':  # as a screen reader does
                            staging.locator('.hd-respond').first.evaluate('e => e.scrollIntoView({ block: "nearest" })')
                            staging.locator('.hd-respond').first.evaluate('e => e.click()')
                        else:
                            self.keys('Enter')
                        self.page.wait_for_timeout(150)
                    self.assert_answered('staging', 'approved', '')

    def test_answer_keys_press_the_highlighted_button(self):
        # Enter once pressed the button with the focus, and not the highlighted one.
        approve = self.page.locator('[data-block-id="staging"] .hd-respond').first
        self.watch_answers(self.approvals())
        approve.focus()
        self.keys('l', 'Enter')
        self.assert_answered('staging', 'changes-requested', '')
        self.watch_answers(self.approvals())
        self.page.locator('[data-block-id="staging"] .hd-respond').last.focus()
        self.keys('Enter')
        self.assert_answered('staging', 'changes-requested', '')
        # A search that goes to another button highlights that one.
        self.watch_answers(self.approvals())
        self.keys('/')
        expect(self.page.locator('#vim-prompt input')).to_be_focused()
        self.page.keyboard.type('request changes')
        self.keys('Enter')
        approve.focus()
        for _ in range(4):
            self.keys('n')
            if self.page.evaluate('''document.querySelector('[data-block-id="staging"] .err').matches('.hd-btn-active')'''):
                break
        self.keys('Enter')
        self.assert_answered('staging', 'changes-requested', '')
        # A button of the page that has the focus is not pressed once a jump highlights a question.
        for jump in ((']',), ('l',)):
            with self.subTest(jump=jump):
                self.watch_answers(self.approvals())
                self.page.locator('[data-report-action="archive"]').focus()
                self.keys(*jump, 'Enter')
                self.assert_answered('production', 'changes-requested' if jump == ('l',) else 'approved', '')
        # Escape gives up the question, and so does the button that has the focus.
        for key in ('Enter', 'Space'):
            with self.subTest(escape=key):
                self.watch_answers(self.approvals())
                approve.focus()
                self.keys('Escape')
                expect(self.page.locator('.panel.ask-focused')).to_have_count(0)
                self.keys(key)
                self.assert_not_answered()
        # A button that kept the focus is not pressed for another question, or out of view.
        self.watch_answers(self.approvals(self.FILLER))
        approve.focus()
        for _ in range(3):  # to its own start, to the text after it, to the next question
            self.keys(']')
        self.armed('deletion')
        self.keys('Enter')
        self.assert_answered('deletion', 'approved', '')
        for key in ('Enter', 'Space'):
            with self.subTest(key=key):
                self.watch_answers(self.approvals(self.FILLER))
                approve.focus()
                self.page.evaluate('window.scrollBy(0, 900)')
                self.keys(key)
                self.assert_not_answered()
                expect(approve).to_be_in_viewport(ratio=1)
                self.keys(key)
                self.assert_answered('staging', 'approved', '')

    def test_answer_keys_answer_once(self):
        # The page loads anew after an answer, so a key that is held or pressed twice meets the next question.
        words = {'type': 'ask', 'id': 'words', 'mode': 'text', 'prompt': 'Say it'}
        for again in ('held', 'twice'):
            for key in ('Enter', 'y', '1'):
                with self.subTest(key=key, again=again):
                    self.watch_answers([words, *self.approvals()] if key == 'Enter' else self.approvals())
                    if key == 'Enter':
                        self.page.locator('.ask-text-input').click()
                        self.page.keyboard.type('hello')
                    for n in range(6):
                        self.page.keyboard.down(key)
                        if again == 'twice':
                            self.page.keyboard.up(key)
                        if n == 0:
                            expect(self.page.locator('.ask-answered')).to_have_count(1)
                    self.page.wait_for_timeout(500 if again == 'held' else 0)
                    self.page.keyboard.down(key) if again == 'held' else None
                    self.page.keyboard.up(key)
                    self.page.wait_for_timeout(200)
                    self.assertEqual(len(self.sent), 1, self.sent)
        # Nor does a page that was just loaded take a press of a button that has the focus.
        self.watch_answers(self.approvals())
        for key in ('Enter', 'Space'):
            self.page.reload()
            self.page.locator('.hd-respond').first.focus()
            self.keys(key)
        self.assert_not_answered()

    def test_answer_keys_go_on_after_an_answer(self):
        # On a page that is open for a while, live.js hears of the answer too.
        self.watch_answers(self.approvals())
        for count, block in enumerate(('production', 'staging', 'deletion'), 1):
            self.page.wait_for_timeout(2200)
            self.armed(block)
            with self.page.expect_event('load'):
                self.keys('y')
            expect(self.page.locator('.ask-answered')).to_have_count(count)
        self.assertEqual([block for block, _, _ in self.sent], ['production', 'staging', 'deletion'])

    def test_answer_keys_go_on_whatever_the_address_says(self):
        for query in ('#sec-2', '?block=staging'):
            for first in ('deletion', 'staging'):
                with self.subTest(query=query, first=first):
                    self.watch_answers(self.approvals())
                    self.page.goto('about:blank')
                    self.page.goto(self.url + '/r/alpha/middle' + query)
                    self.page.wait_for_timeout(450)
                    self.armed('staging')
                    if first == 'deletion':
                        self.keys('Tab')
                    self.armed(first)
                    with self.page.expect_event('load'):
                        self.keys('y')
                    self.armed('production')
                    self.assertEqual(self.sent, [(first, 'approved', '')])
        # The page stays where it was. The next key goes to the question, and the one after answers.
        for query in ('', '#sec-5', '?block=deletion'):
            with self.subTest(far=query):
                blocks = self.approvals()
                self.watch_answers([blocks[0], self.FILLER, blocks[1], self.FILLER, blocks[2]])
                self.page.goto('about:blank')
                self.page.goto(self.url + '/r/alpha/middle' + query)
                self.page.wait_for_timeout(450)
                if not query:
                    self.keys('Tab', 'Tab')
                self.armed('deletion')
                place = self.page.evaluate('scrollY')
                with self.page.expect_event('load'):
                    self.keys('y')
                self.page.wait_for_timeout(600)
                self.armed('production')
                self.assertAlmostEqual(self.page.evaluate('scrollY'), place, delta=120)
                self.keys('y')
                self.assertEqual(len(self.sent), 1)
                self.armed('production')
                expect(self.page.locator('[data-block-id="production"] .ok')).to_be_in_viewport(ratio=1)
                self.keys('y')
                expect(self.page.locator('[data-block-id="production"] .ask-answered')).to_be_visible()
                self.assertEqual(self.sent[-1], ('production', 'approved', ''))
        # Back goes to the question that the address names then.
        self.watch_answers(self.approvals())
        self.page.goto('about:blank')
        self.page.goto(self.url + '/r/alpha/middle?block=staging')
        self.page.locator('#open-asks a[href="#sec-3"]').click()
        self.page.wait_for_timeout(450)
        self.armed('deletion')
        with self.page.expect_event('load'):
            self.keys('y')
        self.armed('production')
        self.page.go_back()
        self.armed('staging')
        self.page.wait_for_timeout(450)
        self.keys('y')
        expect(self.page.locator('[data-block-id="staging"] .ask-answered')).to_contain_text('approved')
        self.assertEqual([sent[0] for sent in self.sent], ['deletion', 'staging'])
        # At a question that is answered, no other one has the keys: by Back, Forward and a link.
        for steps in (('link deletion', 'y', 'back', 'forward'), ('link deletion', 'y', 'link staging', 'y', 'back'), ('link deletion', 'y', 'contents deletion')):
            with self.subTest(steps=steps):
                self.watch_answers(self.approvals())
                self.page.goto('about:blank')
                self.page.goto(self.url + '/r/alpha/middle?block=staging')
                for step in steps:
                    self.page.wait_for_timeout(450)
                    if step == 'y':
                        with self.page.expect_event('load'):
                            self.keys('y')
                        self.armed('production')
                    elif step in ('back', 'forward'):
                        self.page.go_back() if step == 'back' else self.page.go_forward()
                    else:
                        where, name = step.split()
                        self.page.evaluate('''([where, name]) => {
                            const id = document.querySelector(`[data-block-id="${name}"]`).id;
                            document.querySelector(`${where === 'link' ? '#open-asks' : '.toc'} a[href="#${id}"]`).click();
                        }''', [where, name])
                expect(self.page.locator('.panel.ask-focused')).to_have_count(0)
                before = len(self.sent)
                self.page.wait_for_timeout(450)
                self.keys('y')
                self.page.wait_for_timeout(150)
                self.assertEqual(len(self.sent), before)
                self.keys('Tab')
                self.armed('production')

    def test_answer_on_its_way_takes_no_field(self):
        # A note that is begun meanwhile is not cut off, or its letters would be keys.
        self.watch_answers([{'type': 'ask', 'id': 'words', 'mode': 'text', 'prompt': 'Say it'}, *self.approvals()])
        held = []
        self.page.route('**/respond', lambda route: held.append(route))
        self.page.locator('[data-block-id="production"] .ok').click()
        note = self.page.locator('[data-block-id="deletion"] .hd-note')
        note.click()
        expect(self.page.locator('.hd-respond:disabled')).not_to_have_count(0)
        held[0].continue_()
        expect(self.page.locator('[data-block-id="production"] .ask-answered')).to_contain_text('approved')
        self.page.keyboard.type('not yet')
        expect(note).to_have_value('not yet')
        self.assertEqual(len(self.sent), 1)
        # A text answer that is saved in place gives the keys back.
        self.page.unroute('**/respond')
        self.page.locator('.ask-text-input').click()
        self.page.keyboard.type('hello')
        self.keys('Enter')
        expect(self.page.locator('[data-block-id="words"] .ask-answered')).to_contain_text('hello')
        expect(self.page.locator('#status')).to_have_attribute('data-vim-mode', 'NORMAL')
        self.keys('y')  # goes on to an open question, and the next one answers it
        self.assertEqual(len(self.sent), 2)
        self.armed('staging')
        self.keys('y')
        expect(self.page.locator('[data-block-id="staging"] .ask-answered')).to_contain_text('approved')
        expect(note).to_have_value('not yet')

    def test_answer_keys_stay_with_their_question_when_the_report_changes(self):
        path = self.root / 'reports/alpha/middle/report.json'
        for changed in (False, True):
            with self.subTest(question_changed=changed):
                self.watch_answers(self.approvals(self.FILLER))
                self.page.wait_for_timeout(2000)  # live.js waits that long
                self.page.locator('[data-block-id="staging"] .ask-prompt').click()
                self.armed('staging')
                self.keys('l')  # to "request changes"
                top = self.page.evaluate('scrollY')
                report = json.loads(path.read_text())
                report['blocks'][-1]['prompt'] = 'Approve deletion now?'
                if changed:
                    report['blocks'][2]['prompt'] = 'Approve staging and production?'
                with self.page.expect_event('load', timeout=10000):
                    path.write_text(json.dumps(report))
                self.page.wait_for_timeout(450)
                self.assertAlmostEqual(self.page.evaluate('scrollY'), top, delta=2)
                if changed:
                    expect(self.page.locator('.panel.ask-focused')).to_have_count(0)
                    self.keys('y')
                    self.assert_not_answered()
                else:
                    self.armed('staging')
                    self.keys('Enter')
                    self.assert_answered('staging', 'changes-requested', '')
        # If the page could not be loaded anew, a notification that is opened later still goes to its own.
        for before in ('', '?block=deletion'):
            for answered in ('false', 'true'):
                with self.subTest(before=before, answered=answered):
                    self.watch_answers(self.approvals())
                    self.page.goto('about:blank')
                    self.page.goto(self.url + '/r/alpha/middle' + before)
                    self.page.wait_for_timeout(450)
                    self.keys('Tab')
                    self.armed('production' if before else 'staging')
                    self.page.route('**/r/alpha/middle*', lambda route: route.abort(), times=1)
                    self.page.evaluate(f'HDReload({answered})')
                    self.page.wait_for_timeout(300)
                    self.page.goto(self.url + '/r/alpha/middle?block=deletion')
                    self.armed('deletion')
        # N would be "no" on the new page, so the page waits until the search is over.
        self.watch_answers(self.approvals(self.FILLER))
        self.page.wait_for_timeout(2000)
        self.keys('/')
        expect(self.page.locator('#vim-prompt input')).to_be_focused()
        self.page.keyboard.type('Approve')
        self.keys('Enter')
        report = json.loads(path.read_text())
        report['blocks'][-1]['prompt'] = 'Approve deletion today?'
        path.write_text(json.dumps(report))
        expect(self.page.locator('#hd-reload-pending')).to_be_visible(timeout=10000)
        self.keys('n')
        self.assert_not_answered()

    def test_answer_keys_follow_links_and_back(self):
        self.watch_answers(self.approvals())
        for name in ('staging', 'deletion'):
            self.page.evaluate('id => { location.hash = document.querySelector(`[data-block-id="${id}"]`).id }', name)
            self.armed(name)
        self.page.locator('[data-block-id="deletion"] .hd-note').click()
        self.page.go_back()
        self.armed('staging')
        expect(self.page.locator('[data-block-id="deletion"] .hd-note')).not_to_be_focused()
        self.page.evaluate('document.querySelector(\'a[href="#content"]\').click()')  # past the header
        self.armed('staging')
        self.page.locator('[data-report-action="archive"]').focus()
        self.page.go_back()  # to the same question, and Enter does not archive the report
        self.armed('staging')
        expect(self.page.locator('[data-report-action="archive"]')).not_to_be_focused()
        self.page.locator('.open-asks-list a').first.click()
        self.armed('production')
        self.page.locator('.open-asks-list a').nth(1).click()
        self.armed('staging')
        self.page.reload()
        self.page.wait_for_timeout(450)
        self.armed('staging')
        self.keys('Enter')
        self.assert_answered('staging', 'approved', '')
        # Back also returns to the place on the page.
        blocks = self.approvals()
        for where in ('.toc', '#open-asks'):
            with self.subTest(where=where):
                self.watch_answers([blocks[0], self.FILLER, *blocks[1:]])
                self.page.evaluate('window.scrollTo(0, 300)')
                self.page.wait_for_timeout(250)
                self.page.evaluate('where => document.querySelector(`${where} a[href="#sec-4"]`).click()', where)
                self.armed('deletion')
                expect(self.page.locator('[data-block-id="deletion"] .ok')).to_be_in_viewport(ratio=1)
                self.page.go_back()
                self.page.wait_for_timeout(300)
                self.assertAlmostEqual(self.page.evaluate('scrollY'), 300, delta=5)
        # Back at the address without a place, the question of a notification has the keys, or none.
        for query, back in (('?block=staging', 'staging'), ('', None)):
            with self.subTest(query=query):
                self.watch_answers(self.approvals())
                self.page.goto(self.url + '/r/alpha/middle' + query)
                self.page.wait_for_timeout(450)
                self.page.locator('.open-asks-list a').last.click()
                self.armed('deletion')
                self.page.go_back()
                if back:
                    self.armed(back)
                    self.keys('y')
                    self.assert_answered(back, 'approved', '')
                else:
                    expect(self.page.locator('.panel.ask-focused')).to_have_count(0)
                    self.keys('y')
                    self.assert_not_answered()

    def test_link_opened_in_another_tab_leaves_the_keys(self):
        self.watch_answers(self.approvals())
        link = self.page.locator('.open-asks-list a').last
        for key in ('ControlOrMeta', 'Shift'):
            with self.page.context.expect_page() as other:
                link.click(modifiers=[key])
            other.value.close()
            self.armed('production')
        self.keys('y')
        self.assert_answered('production', 'approved', '')

    def test_answer_does_not_fill_the_next_question(self):
        # Firefox fills fields again by their order when a page is loaded anew.
        ask = lambda name, *options: {'type': 'ask', 'id': name, 'mode': 'multi', 'prompt': f'Which {name}?', 'options': options}
        for blocks in ([ask('vegetables', 'carrots', 'peas'), ask('files', 'delete', 'keep')], self.approvals()):
            with self.subTest(first=blocks[0]['id']):
                self.watch_answers(blocks)
                first = self.page.locator(f'[data-block-id="{blocks[0]["id"]}"]')
                if first.locator('.hd-check').count():
                    first.locator('.hd-check').first.check()
                first.locator('.hd-note').fill('only here')
                with self.page.expect_event('load'):
                    first.locator('.hd-respond').first.click()
                self.assertEqual(self.sent[-1][2], 'only here')
                self.page.wait_for_timeout(300)
                self.assertEqual(self.page.locator('.hd-check:checked').count(), 0)
                self.assertEqual(set(self.page.locator('.hd-note').evaluate_all('all => all.map(e => e.value)')), {''})
                self.armed(blocks[1]['id'])
        # Nor if several questions are filled in before the first one is sent.
        self.watch_answers([ask('vegetables', 'carrots', 'peas'), ask('files', 'delete', 'keep'), ask('disks', 'erase', 'keep')])
        for name in ('vegetables', 'files'):
            self.page.locator(f'[data-block-id="{name}"] .hd-check').first.check()
            self.page.locator(f'[data-block-id="{name}"] .hd-note').fill(f'for {name}')
        self.page.locator('[data-block-id="vegetables"] .hd-respond').click()
        expect(self.page.locator('[data-block-id="vegetables"] .ask-answered')).to_contain_text('carrots — for vegetables')
        with self.page.expect_event('load'):
            self.page.locator('[data-block-id="files"] .hd-respond').click()
        self.page.wait_for_timeout(300)
        self.assertEqual([(sent[0], sent[2]) for sent in self.sent], [('vegetables', 'for vegetables'), ('files', 'for files')])
        self.assertEqual(self.page.locator('.hd-check:checked').count(), 0)
        self.assertEqual(self.page.locator('[data-block-id="disks"] .hd-note').input_value(), '')

    def test_enter_sends_a_typed_answer(self):
        self.watch_answers([{'type': 'ask', 'id': 'words', 'mode': 'text', 'prompt': 'Say it'}, *self.approvals()])
        field = self.page.locator('.ask-text-input')
        self.armed('words')
        self.keys('Enter')  # into the field
        expect(field).to_be_focused()
        self.keys('Enter')  # nothing is typed yet
        self.assert_not_answered()
        self.page.keyboard.type('yes 1')
        self.assert_not_answered()
        self.keys('Enter')
        self.assert_answered('words', 'yes 1', '')
        # A draft that is left and out of view is not sent for another question.
        self.watch_answers([{'type': 'ask', 'id': 'words', 'mode': 'text', 'prompt': 'Say it'}, self.FILLER, *self.approvals()])
        field.click()
        self.page.keyboard.type('not done')
        self.keys('Escape')
        expect(self.page.locator('#status')).to_have_attribute('data-vim-mode', 'NORMAL')
        self.page.locator('[data-block-id="staging"] .ok').scroll_into_view_if_needed()
        self.keys('Enter')
        self.assert_not_answered()
        self.armed('production')
        self.keys('Enter')
        self.assert_answered('production', 'approved', '')
        # Scrolled away from, it comes back. The keys do not go to another question meanwhile.
        self.watch_answers([{'type': 'ask', 'id': 'words', 'mode': 'text', 'prompt': 'Say it'}, self.FILLER, *self.approvals()])
        field.click()
        self.page.keyboard.type('yes 2')
        self.page.evaluate('window.scrollTo(0, document.body.scrollHeight)')
        self.keys('Enter')
        self.assert_not_answered()
        self.armed('words')
        self.keys('Enter')
        self.assert_answered('words', 'yes 2', '')

    def test_answer_keys_and_the_search(self):
        # N is the next match until the search is closed, also if it found nothing.
        for term in ('Needle', 'no such words', ''):
            with self.subTest(term=term):
                self.watch_answers(self.approvals(self.FILLER))
                self.keys('/')
                self.page.keyboard.type(term)
                self.keys('Enter', 'n', 'n')
                self.assert_not_answered()
                self.keys('Escape', 'Tab', 'n')
                self.assert_answered('production', 'changes-requested', '')
        # The words that a question had before are not searched, so Y does not answer what it is now.
        self.watch_answers(self.approvals())
        self.page.locator('[data-block-id="production"] .ok').click()
        expect(self.page.locator('[data-block-id="production"] .ask-answered')).to_be_visible()
        blocks = self.approvals()
        blocks[0]['prompt'] = 'Approve the whole rollout?'
        self.rewrite_blocks(blocks)
        expect(self.page.locator('.ask-then')).to_contain_text('Approve production?')
        for opened in (False, True):
            if opened:
                self.page.locator('.ask-then summary').click()
                expect(self.page.locator('.ask-then div')).to_be_visible()
            self.keys('/')
            expect(self.page.locator('#vim-prompt input')).to_be_focused()
            self.page.keyboard.type('Approve production')
            self.keys('Enter')
            expect(self.page.locator('.vim-match')).to_have_count(0)
            self.keys('Escape', 'Tab')
        # Nor is the answer that it had: one of the options then may be another one now.
        pick = {'type': 'ask', 'id': 'pick', 'mode': 'choice', 'prompt': 'Where to?', 'options': ['Staging area', 'Wait']}
        self.watch_answers([pick, *self.approvals()])
        self.page.locator('[data-block-id="pick"] .hd-respond').first.click()
        expect(self.page.locator('[data-block-id="pick"] .ask-answered')).to_be_visible()
        self.rewrite_blocks([{**pick, 'options': ['All regions', 'Wait']}, *self.approvals()])
        expect(self.page.locator('.ask-earlier')).to_contain_text('Staging area')
        self.keys('/')
        expect(self.page.locator('#vim-prompt input')).to_be_focused()
        self.page.keyboard.type('Staging area')
        self.keys('Enter')
        expect(self.page.locator('.vim-match')).to_have_count(0)
        self.keys('Escape')
        # A search for nothing goes nowhere, also if an earlier one found something.
        self.watch_answers(self.approvals())
        self.keys('/')
        expect(self.page.locator('#vim-prompt input')).to_be_focused()
        self.page.keyboard.type('staging')
        self.keys('Enter', 'Tab')
        self.armed('deletion')
        self.keys('/')
        expect(self.page.locator('#vim-prompt input')).to_be_focused()
        self.keys('Enter')
        self.armed('deletion')
        self.keys('Escape')
        # Enter that confirms a word of an input method does not end the search.
        self.watch_answers(self.approvals())
        self.keys('/')
        expect(self.page.locator('#vim-prompt input')).to_be_focused()
        self.page.keyboard.type('staging')
        for word in ({'isComposing': True}, {'keyCode': 229}):
            self.page.evaluate("init => document.activeElement.dispatchEvent(new KeyboardEvent('keydown', {key: 'Enter', bubbles: true, cancelable: true, ...init}))", word)
            expect(self.page.locator('#vim-prompt input')).to_be_focused()
            self.armed('production')
        self.page.evaluate("document.activeElement.dispatchEvent(new KeyboardEvent('keydown', {key: 'Escape', keyCode: 229, bubbles: true, cancelable: true}))")
        self.assertFalse(self.page.evaluate('VimNav.searching()'))
        self.normal()
        self.keys('/')
        expect(self.page.locator('#vim-prompt input')).to_be_focused()
        self.page.keyboard.type('staging')
        self.keys('Enter')
        self.armed('staging')
        self.keys('Escape')
        # A search that ends in other text leaves the highlight where it was. While it is typed it
        # passes other questions: "ro" is in "Approve".
        self.watch_answers([*self.approvals(), {'type': 'prose', 'markdown': 'The rollback plan is ready.'}])
        self.page.locator('[data-block-id="staging"] .hd-note').click()
        self.page.keyboard.type('mine')
        self.normal()
        self.keys('l', '/')
        expect(self.page.locator('#vim-prompt input')).to_be_focused()
        self.page.keyboard.type('rollback')
        self.keys('Enter')
        self.armed('staging')
        self.keys('Enter')
        self.page.wait_for_timeout(150)
        if not self.sent:  # its buttons were not in view
            self.keys('Enter')
        self.assert_answered('staging', 'changes-requested', 'mine')
        # Y answers the question that the search went to.
        for between, words in (((), 'Approve staging'), ((self.FILLER,), 'Approve staging'), ((), 'Second')):
            with self.subTest(apart=bool(between), words=words):
                blocks = self.approvals(*between)
                blocks[1 + len(between)]['title'] = 'Second gate'  # the list of open questions has it too
                self.watch_answers(blocks)
                self.keys('/')
                expect(self.page.locator('#vim-prompt input')).to_be_focused()
                self.page.keyboard.type(words)
                expect(self.page.locator('.vim-match-current')).to_be_visible()
                self.keys('Enter')
                self.armed('staging')
                self.keys('y')
                self.assert_answered('staging', 'approved', '')

    def test_finished_report_with_unusable_answers_asks_nothing(self):
        path = self.root / 'reports/alpha/middle/report.json'
        report = json.loads(path.read_text())
        report['blocks'] = self.approvals()
        answers = path.with_name('responses.json')
        other = {'version': 1, 'project': 'beta', 'run': 'other', 'responses': {'staging': {'block': 'staging', 'value': 'approved', 'at': '2026-01-01T00:00:00Z'}}}
        for text, why in (('{bad', 'cannot be read'), (json.dumps(other), 'belong to another report')):
            for status in ('done', 'awaiting-review'):
                with self.subTest(why=why, status=status):
                    report['status'] = status
                    path.write_text(json.dumps(report))
                    answers.write_text(text)
                    self.report()
                    closed = status == 'done'
                    expect(self.page.locator('.ask-answered')).to_have_count(3 if closed else 0)
                    expect(self.page.locator('.hd-respond')).to_have_count(0 if closed else 6)
                    expect(self.page.locator('#open-asks')).to_have_count(0 if closed else 1)
                    if closed:
                        expect(self.page.locator('.ask-answered').first).to_contain_text(why)
                    answers.unlink()

    def test_answer_keys_ignore_the_note_of_a_failed_answer(self):
        # "Not saved" beside the first button must not make N press that button.
        address, sent = self.url + '/r/alpha/middle', []
        self.page.route('**/r/alpha/middle?thread=x', lambda route: route.fulfill(response=route.fetch(url=address)))

        def refuse(route):
            sent.append(route.request.post_data_json['value'])
            route.fulfill(status=409, body='It changed.')
        self.page.route('**/r/alpha/middle/respond*', refuse)
        for block, yes, no in (({'type': 'approval', 'id': 'ship', 'prompt': 'Ship it?'}, 'approved', 'changes-requested'),
                               ({'type': 'ask', 'id': 'sure', 'prompt': 'Are you sure?', 'mode': 'yesno'}, 'yes', 'no')):
            self.rewrite_blocks([block])
            for query in ('?thread=x', ''):
                with self.subTest(block=block['type'], query=query):
                    sent.clear()
                    self.page.goto(address + query)
                    self.page.wait_for_timeout(450)
                    for count, (key, value) in enumerate((('y', yes), ('n', no), ('y', yes), ('n', no)), 1):
                        self.keys(key)
                        button = self.page.locator(f'.hd-respond[data-value="{value}"]')
                        expect(button).to_be_enabled(timeout=3000)
                        expect(self.page.locator('.ask-failed')).to_have_text('Not saved. It changed.', timeout=3000)
                        self.assertEqual(sent[count - 1:], [value])

        # A text answer has no "no" button, so N sends nothing.
        self.rewrite_blocks([{'type': 'ask', 'id': 'name', 'prompt': 'Enter a name', 'mode': 'text'}])
        sent.clear()
        self.page.goto(address + '?thread=x')
        self.page.locator('.ask-text-input').fill('Rose')
        button = self.page.locator('.hd-respond')
        button.click()
        expect(self.page.locator('.ask-failed')).to_have_text('Not saved. It changed.', timeout=3000)
        self.normal()
        self.keys('n')
        self.page.wait_for_timeout(200)
        self.assertEqual(sent, ['Rose'])

    def test_question_that_changed_keeps_what_was_typed(self):
        # The page does not hear of the change, as on a phone that was asleep.
        self.page.route('**/events', lambda route: route.abort())
        saved = self.root / 'reports/alpha/middle/responses.json'
        report = saved.with_name('report.json')
        side = lambda tag: {'tag': tag, 'title': f'Way {tag}', 'items': []}
        for block, draft, keys in (
                ({'type': 'approval', 'id': 'ship', 'prompt': 'Ship to testers?'}, '.hd-note', ['y']),
                ({'type': 'ask', 'id': 'name', 'prompt': 'Name the testers', 'mode': 'text'}, '.ask-text-input', ['l', 'Enter']),
                ({'type': 'ask', 'id': 'who', 'prompt': 'Which testers?', 'options': ['Ana', 'Bo']}, '.hd-note', ['1']),
                ({'type': 'ask', 'id': 'all', 'prompt': 'Which testers?', 'mode': 'multi', 'options': ['Ana', 'Bo']}, '.hd-note', ['Enter']),
                ({'type': 'decision', 'id': 'way', 'prompt': 'Which testers?', 'a': side('A'), 'b': side('B')}, '.hd-note', ['1'])):
            with self.subTest(block=block['id']):
                saved.unlink(missing_ok=True)
                other = {'type': 'approval', 'id': 'other', 'prompt': 'Something else?'}
                self.rewrite_blocks([block, other])
                if block['id'] == 'all':
                    self.keys('1')
                field = self.page.locator('#sec-1 ' + draft)
                field.fill('only on Friday')
                self.keys('Escape')
                expect(self.page.locator('#status')).to_have_attribute('data-vim-mode', 'NORMAL')
                changed = json.loads(report.read_text())
                changed['blocks'][0]['prompt'] = 'Everyone instead of the testers?'
                report.write_text(json.dumps(changed))
                self.keys(*keys)
                expect(self.page.locator('#sec-1 .ask-failed')).to_have_text(
                    'Not saved. This question changed after you opened the page. Copy what you typed, then reload.')
                expect(field).to_have_value('only on Friday')
                expect(self.page.locator('#sec-1 .hd-respond').first).to_be_enabled()
                self.assertFalse(saved.exists())
                # The other question on the same page did not change.
                self.page.locator('#sec-2 .hd-respond').first.click()
                expect(self.page.locator('#sec-2 .ask-answered')).to_contain_text('approved')
                expect(field).to_have_value('only on Friday')
                self.assertEqual(list(json.loads(saved.read_text())['responses']), ['other'])
                self.page.reload()
                expect(self.page.locator('#sec-1 .ask-prompt')).to_contain_text('Everyone instead')

    def test_saving_one_answer_keeps_what_is_typed_in_another(self):
        ship = {'type': 'approval', 'id': 'ship', 'prompt': 'Ship to testers?'}
        name = {'type': 'ask', 'id': 'name', 'prompt': 'Name the testers', 'mode': 'text'}
        days = {'type': 'ask', 'id': 'days', 'prompt': 'Which days?', 'mode': 'multi', 'options': ['Monday', 'Friday']}
        self.rewrite_blocks([ship, name, days])
        self.page.locator('#sec-1 .hd-note').fill('only the six')
        self.page.locator('#sec-3 .hd-note').fill('<b>mornings</b>')
        self.page.locator('#sec-3 .hd-check').first.check()
        self.page.locator('#sec-3 .hd-check').last.check()
        self.page.wait_for_timeout(2100)  # a page that just loaded does not look for news yet
        self.page.locator('#sec-3 .hd-respond').click()
        answered = self.page.locator('#sec-3 .ask-answered')
        expect(answered).to_have_text('▸ saved Monday, Friday — <b>mornings</b>')
        expect(self.page.locator('#sec-3 .ask-controls')).to_have_count(0)
        expect(self.page.locator('.open-asks-count')).to_have_text('2 unanswered')
        expect(self.page.locator('.open-asks-list a')).to_have_count(2)
        # Deck hears of the answer, and does not reload either.
        expect(self.page.locator('#hd-reload-pending')).to_be_visible(timeout=8000)
        expect(self.page.locator('#sec-1 .hd-note')).to_have_value('only the six')
        self.page.locator('#sec-2 .ask-text-input').fill('Ana')
        self.page.locator('#sec-2 .hd-respond').click()
        expect(self.page.locator('#sec-2 .ask-answered')).to_have_text('▸ saved Ana')
        expect(self.page.locator('#sec-1 .hd-note')).to_have_value('only the six')
        # While an answer is on its way, nothing can be added that it would not have.
        held = []
        self.page.route('**/respond', lambda route: held.append(route))
        self.normal()
        self.keys('Tab', 'y')
        expect(self.page.locator('#sec-1 .hd-note')).to_have_js_property('readOnly', True)
        held[0].fulfill(status=500, body='no')
        expect(self.page.locator('#sec-1 .ask-failed')).to_have_text('Not saved. Try again.')
        expect(self.page.locator('#sec-1 .hd-note')).to_have_js_property('readOnly', False)
        self.page.unroute('**/respond')
        # Nothing else is typed, so the last one reloads as ever.
        self.normal()
        self.keys('Tab', 'y')
        expect(self.page.locator('#sec-1 .ask-answered')).to_contain_text('approved — only the six')
        expect(self.page.locator('#sec-2 .ask-answered')).to_contain_text('answered Ana')
        expect(self.page.locator('#sec-3 .ask-answered')).to_contain_text('answered Monday, Friday — <b>mornings</b>')
        expect(self.page.locator('.open-asks')).to_have_count(0)

    def test_saving_one_answer_keeps_what_is_ticked_in_another(self):
        days = {'type': 'ask', 'id': 'days', 'prompt': 'Which days?', 'mode': 'multi', 'options': ['Monday', 'Friday']}
        self.rewrite_blocks([{'type': 'approval', 'id': 'ship', 'prompt': 'Ship to testers?'}, days])
        self.page.locator('#sec-2 .hd-check').last.check()
        self.page.wait_for_timeout(2100)
        self.page.locator('#sec-1 .hd-respond').first.click()
        expect(self.page.locator('#sec-1 .ask-answered')).to_have_text('▸ saved approved')
        expect(self.page.locator('#hd-reload-pending')).to_be_visible(timeout=8000)
        expect(self.page.locator('#sec-2 .hd-check').last).to_be_checked()
        # A key cannot tick what an answer on its way does not have.
        held = []
        self.page.route('**/respond', lambda route: held.append(route))
        self.normal()
        self.keys('Tab', 'Enter', '1')
        self.assertEqual(json.loads(held[0].request.post_data)['values'], ['Friday'])
        expect(self.page.locator('#sec-2 .hd-check').first).not_to_be_checked()
        held[0].abort()

    def test_tab_goes_on_from_an_answer_saved_in_place(self):
        ask = lambda id: {'type': 'approval', 'id': id, 'prompt': f'Ship {id}?'}
        for back, want in ((False, '#sec-3'), (True, '#sec-1')):
            with self.subTest(back=back):
                (self.root / 'reports/alpha/middle/responses.json').unlink(missing_ok=True)
                self.rewrite_blocks([ask('one'), ask('two'), ask('three')])
                self.page.locator('#sec-1 .hd-note').fill('not yet')
                self.normal()
                self.keys('Tab', 'y')
                expect(self.page.locator('#sec-2 .ask-answered')).to_have_text('▸ saved approved')
                self.keys('Shift+Tab' if back else 'Tab')
                expect(self.page.locator(want)).to_have_class(re.compile('ask-focused'))

    def test_answer_to_other_words_is_asked_again(self):
        block = {'type': 'approval', 'id': 'ship', 'prompt': 'Ship to **testers**?'}
        self.rewrite_blocks([block])
        self.page.locator('.hd-note').fill('fine by me')
        self.page.locator('.hd-respond').first.click()
        expect(self.page.locator('.ask-answered')).to_contain_text('approved')
        self.rewrite_blocks([{**block, 'prompt': 'Ship to everyone?'}])
        earlier = self.page.locator('.ask-earlier')
        expect(earlier).to_contain_text('earlier answer: approved — fine by me')
        expect(earlier).to_contain_text('It was given to other words, so it does not count.')
        expect(self.page.locator('.open-asks-count')).to_have_text('1 unanswered')
        then = self.page.locator('.ask-then')
        expect(then.locator('div')).not_to_be_visible()
        self.keys('w')
        expect(then.locator('div')).to_have_text('Ship to **testers**?\nApprove or request changes')
        self.keys('w')
        expect(then.locator('div')).not_to_be_visible()
        self.keys('n')
        expect(self.page.locator('.ask-answered')).to_contain_text('changes-requested')
        prior = self.page.locator('.ask-prior-item')
        expect(prior.locator('summary')).to_have_text(re.compile(r'^was approved — fine by me · .* · given to other words$'))
        expect(prior.locator('div')).not_to_be_visible()
        prior.locator('summary').press('Enter')
        expect(prior.locator('div')).to_have_text('Ship to **testers**?\nApprove or request changes')
        expect(self.page.locator('.ask-earlier')).to_have_count(0)
        self.page.goto(self.url)
        self.keys('g', 'p')
        self.rewrite_blocks([{**block, 'prompt': 'Ship to nobody?'}])
        self.page.goto(self.url)
        self.keys('g', 'p')
        row = self.page.locator('.hist-resp', has_text='ship').first
        expect(row).to_have_text(re.compile(r'^ship → changes-requested · to other words'))

    def test_section_jumps_clear_sticky_header(self):
        self.rewrite_blocks([{'type': 'prose', 'title': f'Section {n}', 'markdown': 'Paragraph.\n\n' * 12} for n in range(6)])
        self.keys('g', 'g', ']')
        expect(self.page.locator('#sec-1')).to_have_class('panel vim-flash')
        self.keys(']')
        expect(self.page.locator('#sec-2')).to_have_class('panel vim-flash')
        self.assertGreaterEqual(self.page.locator('#sec-2').bounding_box()['y'],
                                self.page.locator('.term-chrome').bounding_box()['height'])
        self.keys('[')
        expect(self.page.locator('#sec-1')).to_have_class('panel vim-flash')
        toc = self.page.locator('.toc a').first
        self.assertGreater(toc.locator('.dots').bounding_box()['width'], 80)
        toc.focus()
        self.keys('Enter')
        expect(self.page).to_have_url(self.url + '/r/alpha/middle#sec-1')

    def test_project_disclosures_support_native_keyboard(self):
        self.keys('g', 'p')
        tracked = self.page.locator('.tracked-head')
        tracked.focus()
        self.keys('Enter')
        expect(tracked).to_have_attribute('aria-expanded', 'true')
        expect(tracked).to_be_focused()
        disclosure = self.page.locator('button.proj-sec').first
        disclosure.focus()
        self.keys('Enter')
        expect(disclosure).to_have_attribute('aria-expanded', 'false')
        expect(disclosure).to_be_focused()

    def test_project_history_links_use_parent_project(self):
        self.keys('g', 'p')
        links = self.page.locator('#view-projects .hist-head')
        expect(links).to_have_count(4)
        for href in links.evaluate_all('(nodes) => nodes.map(n => n.getAttribute("href"))'):
            self.assertNotIn('undefined', href)
        link = links.first
        url = link.get_attribute('href')
        link.focus()
        self.keys('Enter')
        expect(self.page).to_have_url(self.url + url)
        expect(self.page.locator('h1')).to_be_visible()

    def test_ime_composition_does_not_trigger_actions(self):
        self.page.evaluate("document.body.dispatchEvent(new KeyboardEvent('keydown', {key:'x', isComposing:true, bubbles:true}))")
        expect(self.page.locator('#view-inbox .inbox-item')).to_have_count(4)
        self.page.locator('.sort-toggle').focus()
        self.page.evaluate("document.activeElement.dispatchEvent(new KeyboardEvent('keydown', {key:' ', isComposing:true, bubbles:true}))")
        self.keys('s')
        expect(self.page.get_by_role('dialog', name='Settings')).to_have_count(0)

    def test_responsive_layout_drawer_and_focus(self):
        for width in [360, 393, 768, 1024, 1440]:
            self.page.set_viewport_size({'width': width, 'height': 900})
            self.assertLessEqual(self.page.evaluate('document.documentElement.scrollWidth'), width)
        self.page.set_viewport_size({'width': 393, 'height': 852})
        sidebar = self.page.locator('.sidebar')
        # matchMedia's viewport-change event is asynchronous in Chromium.
        expect(sidebar).to_have_attribute('inert', '')
        menu = self.page.get_by_role('button', name='Toggle navigation')
        menu.click()
        expect(menu).to_have_attribute('aria-expanded', 'true')
        expect(sidebar).to_have_attribute('role', 'dialog')
        self.keys('Shift+Tab', 'Tab')
        self.assertTrue(sidebar.evaluate('(node) => node.contains(document.activeElement)'))
        self.keys('Escape')
        expect(menu).to_be_focused()
        expect(menu).to_have_attribute('aria-expanded', 'false')
        expect(sidebar).to_have_attribute('inert', '')
        menu.click()
        self.page.locator('.drawer-scrim').click(position={'x': 380, 'y': 400})
        expect(menu).to_have_attribute('aria-expanded', 'false')
        self.report()
        self.assertLessEqual(self.page.evaluate('document.documentElement.scrollWidth'), 393)
        self.keys('G')
        self.assertAlmostEqual(self.page.locator('.term-chrome').bounding_box()['y'], 0, delta=1)
        self.page.get_by_role('button', name='Toggle navigation').click()
        expect(sidebar).to_have_attribute('role', 'dialog')
        self.keys('Escape')


if __name__ == '__main__':
    unittest.main(verbosity=2)
