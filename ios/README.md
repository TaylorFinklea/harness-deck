# Harness Deck for iPhone

A native SwiftUI companion to the harness-deck dashboard. It reads the
**Inbox** (open alerts and reports that are waiting for your answer) and
**Reports** from one or more harness-deck hosts over your tailnet. From your
phone you can answer report questions and acknowledge, resolve, reopen or add
notes to alerts.

This app is separate from the Go server. It adds no dependencies to it and
has none of its own: SwiftUI, Foundation, and a local Swift package.

## Layout

```
ios/
  project.yml                      XcodeGen spec (the .xcodeproj is generated and git-ignored)
  HarnessDeck/                     the app target: SwiftUI views only
    App/HarnessDeckApp.swift
    App/NotificationReceiver.swift   handles a tap on an existing notification
    Views/                         Inbox, Reports, Hosts, detail screens
  DeckTrialUITests/                Simulator screen and banner checks
  trial.py, trial_checks.py        disposable hosts and test coordination
  Packages/HarnessDeckKit/         everything that isn't a view, with its tests
    Sources/HarnessDeckKit/
      Models.swift                 API v1 wire models (lenient decoding)
      Host.swift                   host records, .ts.net address validation, ItemKey
      APIPaths.swift               URL building, one percent-encoded segment at a time
      APIClient.swift              hardened URLSession client
      Actions.swift                validated writes (answers, alert actions, notes)
      Storage.swift                private host list and summary cache
      AppModel.swift               hosts, parallel sync, merged feeds, filter
      DetailModel.swift            detail load/submit with conflict and uncertainty handling
      NotificationTarget.swift     resolves a destination against existing host pins
      ReportText.swift             native headings, lists, emphasis and code
      DemoData.swift               DEBUG-only synthetic data (previews, `-demo`)
    Tests/HarnessDeckKitTests/     XCTest; URLProtocol stubs, no network
```

## Try two computers in Simulator

With Xcode, XcodeGen, Go and Python 3 installed, run this from the repository root.

```sh
python3 ios/trial.py
```

The first build can take a minute. The command opens **Deck Trial** in a
dedicated iPhone simulator. It prints two local desktop addresses and starts
two real Go servers with disposable reports and alerts. Leave the terminal
running. No Tailscale login or signing team is required.

1. Open **Reports** to see a completed audit. In **Inbox**, choose a map for the
   laptop. Check its desktop report.
2. Type `laptop stop` in the terminal and refresh the app. The laptop’s saved
   rows stay visible. Choose a different map for the homelab and check its desktop report.
3. Type `laptop alert` while it is offline, then `laptop start`. Tap **Try Again**
   to see the new failure. Repeat `laptop alert` with its confirmation open to
   exercise the changed-item warning.
4. Type `relaunch` to check saved answers. Use `quit` to stop both servers
   and discard their temporary homes. Run again for a fresh trial.

Both names accept `start`, `stop` and `alert`. The trial uses its own
bundle ID and cache. Only the Debug simulator build can map the two fixture
names (`laptop.demo.ts.net` and `homelab.demo.ts.net`) to the local consoles.
This exercises real storage and writes but skips tailnet DNS, TLS and peer
authorization. Use only disposable content. The offline `-demo` preview
described below still uses static examples.

### Run the automated trial

```sh
python3 ios/trial.py --test --headless
```

Use an English-language iPhone Simulator with banners enabled. By default
the command reuses or creates **Harness Deck Trial**. Add
`--device <disposable-simulator-UDID>` to select another test simulator.
The test installs a Debug-only Deck Trial bundle and grants it permission
to show test alerts. It drives the screens with XCUITest. Keep that
simulator free until the command exits.

The test filters the running app to Laptop and opens a Homelab question
from an injected banner. It then terminates the app and opens a Laptop
alert from a second banner. The host files must stay byte-identical.
It checks a stale confirmation, cancellation, answers on both hosts,
cached reports during an outage, recovery, large text and Add Host.
The Go servers stop on exit. The dedicated Simulator and its test app
remain available for the next run.

### Notification destinations

A tap reads the `hdeck` dictionary in the notification. For example,

```json
{"hdeck":{"host_id":"<existing host ID>","kind":"report","project":"atlas","id":"region","block_id":"region"}}
```

For alerts use `"kind":"alert"` and omit `block_id`. The app looks up one
saved host by its pinned ID and requests the current item from that host.
A tap cannot add a host, set an address or submit an answer. An open
question appears first. If it closed, the app shows the current report.
Missing or offline items do not fall back to another computer. Only the
Simulator trial requests permission. No device token or sender is involved.

## Build and test

You need Xcode 16 or later (built here with Xcode 27.3), with XcodeGen
(`brew install xcodegen`). The app targets iOS 17 or later.

```sh
cd ios
xcodegen generate                                   # writes HarnessDeck.xcodeproj (git-ignored)

# Core logic tests run on the Mac with no simulator:
(cd Packages/HarnessDeckKit && swift test)

# Build the app for the simulator, unsigned:
DD=$(mktemp -d)
xcodebuild -project HarnessDeck.xcodeproj -scheme HarnessDeck \
  -destination 'generic/platform=iOS Simulator' \
  -derivedDataPath "$DD" CODE_SIGNING_ALLOWED=NO build

# The same tests on an iOS simulator you already have (any runtime >= 17):
xcodebuild -project HarnessDeck.xcodeproj -scheme HarnessDeck \
  -destination 'id=<simulator-udid>' -derivedDataPath "$DD" CODE_SIGNING_ALLOWED=NO test
rm -rf "$DD"
```

To get synthetic data with no network, launch a Debug build with `-demo`. Add
`-demoOpen report` or `-demoOpen alert` to open a detail screen straight away.
The `#Preview` in `RootView.swift` uses the same data. `DemoData.swift` is
compiled only into Debug builds.

To run on a device, open the generated project, choose your own team under
Signing & Capabilities, and run. The repo doesn't set up a team or
production signing.

## Using it

1. On each computer, open [Hosts → Connection](../docs/HOSTS.md), select
   built-in or system Tailscale, enable sharing and copy the HTTPS address.
2. On the phone, connect Tailscale as the same user.
3. Open **Hosts → +** and enter the address. Use port 443 for the built-in
   helper and include `:7420` for system Tailscale. The app records the host
   ID after the first successful connection.
4. Add more hosts the same way. Use the filter button in Inbox or Reports to
   show a single host.

## Security model

- **Tailnet HTTPS only.** An address is accepted only if it is
  `https://<machine>.<tailnet>.ts.net[:port]`. Addresses with a user name,
  password, path, query or fragment, plain `http`, IP addresses and any
  other domain are refused. TLS uses the system's default trust (Tailscale
  certificates are publicly trusted). App Transport Security keeps its
  strict defaults, with no exceptions.
- **The server decides who may connect.** The app sends no credentials,
  tokens or cookies. Access control is the server's job (the "owner-checked
  secure channel").
- **Hardened session.** The session is ephemeral, with no cookie store, no
  credential store and no URL cache. It never follows a redirect, and it
  checks that the response came from the URL it requested. Responses are
  capped at 4 MB, requests time out after 15 s, and nothing is retried
  automatically.
- **Identity pinning.** The first successful connection stores the host's
  `host_id`. Any later inbox or detail response with a different (or
  missing) `host_id` is refused, and none of its data is shown. Every write
  carries the pinned `host_id`, and the app won't send a write whose
  `host_id` differs from the pin. Two host entries can't pin the same
  server. If you reinstall a server, remove the host and add it again.
- **Independent hosts.** All hosts are fetched in parallel. If one host is
  slow, fails or sends bad data, the others still show. Items are keyed by
  `host_id + type + project + id`, so the same project or id on two hosts
  are always two separate items.
- **Private, read-only cache.** Only inbox *summaries* are saved: titles,
  states and counts. They go in Application Support with complete file
  protection and mode `0600`, and are excluded from backup. The app uses
  them only for display, marked "saved", until the next sync succeeds. They
  are dropped if the pinned identity changes and deleted when you remove the
  host. Report bodies, alert notes and questions are always fetched live
  and never written to disk. While the app is in the background, a cover
  hides its content from the app switcher.
- **Native reading.** Reports support headings, bullets, bold, inline code
  and fenced code. Unsupported content stays text. Alerts, notes and
  questions remain literal. No web view, link loading or HTML execution.
- **Writes are explicit and never replayed.** Every write goes through a
  confirmation that names the host and summarizes what will be sent. Every
  write has a new `request_id`. Answers are checked against the offered
  options before sending. Free text is capped at 4 KB and must not contain
  control characters. Alert actions are offered only when they make sense
  for the alert's current state, and an unrecognized state gets no actions,
  only notes. Writes are never queued offline.
  - `200`: the detail and that host's inbox are fetched again.
  - `409`: the item changed on the host. The app reloads it and you have to
    review and confirm again. The old confirmation is tied to the old
    `version` and is refused locally.
  - The outcome is unknown when the connection drops, the server returns a
    5xx, or the response can't be read. Actions on that item are then locked
    until it reloads successfully, so you decide again based on its real
    state.
  - Any other error is shown as the server's plain-text message (sanitized,
    280 characters at most).
- **Out of scope by design:** push notifications (APNs), accounts, terminal
  or herdr access, agent instructions, fixers, deletion and any admin
  action.

## Remote API v1 (what the app expects)

All paths are under the host's base URL. Each `{segment}` is percent-encoded
on its own.

| Request | Response (200, JSON object) |
|---|---|
| `GET /api/v1/inbox` | `{host_id, name, reports:[{project, run, title, created, harness, status, verdict, open_asks}], alerts:[{project, id, state, severity, title, count, updated, pending}]}` |
| `GET /api/v1/reports/{project}/{run}` | `{host_id, version, title, text, questions:[{id, prompt, mode, options}]}` (unanswered questions only) |
| `GET /api/v1/alerts/{project}/{id}` | `{host_id, version, title, text, state, notes:[{by, kind, text, at}]}` |
| `POST /api/v1/reports/{project}/{run}` | body `{host_id, version, request_id, block, value, values?, note?}` |
| `POST /api/v1/alerts/{project}/{id}` | body `{host_id, version, request_id, action: "ack"\|"resolve"\|"reopen"\|"", kind: "comment", text?}` (`action: ""` adds a note) |

- `mode` is one of `choice | multi | text | yesno | decision | approval`.
- For `multi`, `values` lists the selection in the host's option order, and
  `value` is the same list joined with `", "`, as the dashboard sends it.
- For `yesno` with no options, the answers are `yes` and `no`. For
  `approval` with no options, they are `approved` and `changes-requested`.
- `409` means the item is stale. Any other non-200 response carries a plain
  text body.
- Decoding is lenient. Unknown fields are ignored. A missing or `null`
  string becomes `""`, a list becomes `[]`, and a number becomes `0`. A
  malformed list element is dropped. Summaries without their path fields
  are hidden.
- An unknown question `mode` is shown read-only. An unknown alert `state` is
  shown as-is.

## Known gaps

- A live connection to a real tailnet and a physical phone still need verification.
- Before distribution, review signing, the existing brand icon and privacy disclosures.
- Notification delivery and background refresh are deferred. The app syncs
  at launch, when it comes back to the foreground and on pull-to-refresh.
  Simulator banners exercise navigation only.
