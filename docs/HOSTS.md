# Connect your hosts

Each computer keeps its own reports, alert history and decisions. Install Harness
Deck on each one. If you close your laptop, the iPhone can still reach the
homelab directly. There is no central account or forwarding host.

## A laptop, a homelab and an iPhone

1. On the homelab, open the local dashboard with `hdeck open`. Choose **Hosts →
   Connection → Built-in Tailscale**, choose a device name, enable sharing and
   apply. Follow the sign-in link. If you already run Tailscale there, choose
   **This computer’s Tailscale** to use that device instead.
2. On the laptop, select either Tailscale mode. Leave sharing off to view the
   homelab without exposing laptop reports. Add the homelab's HTTPS address
   shown in Connection. Enable sharing on the laptop if your phone should
   see work running there too.
3. On the iPhone, connect the Tailscale app as the same user, then add each
   sharing computer separately in the [native companion](../ios/README.md).
   The phone remembers each host independently. It never needs the laptop to
   reach the homelab.

Hosts groups open questions and alerts above quiet reports. Filter by host
or project. Details use text and structured choices. Open the full dashboard
locally for custom visuals, terminal controls, instructions or fixers.
A comment adds context to an alert. It does not start an agent.

A failed refresh leaves the last known summaries marked stale. The desktop
keeps them in the current page. The iPhone stores protected summaries on the
device. Actions require a live detail and a matching host and revision. No
background queue replays a tap. If confirmation is lost, refresh and check
the item before acting again.

## Tagged hosts and individual devices

Choose **Selected Tailscale devices** on each host. Apply once with no
grants. The helper joins your existing tailnet and lists candidates locally.
No peer can use the inbox yet. Keep your existing tags and network policy.
Both the network policy and Deck must allow each connection.

Compare each host's stable ID on its own console. For a phone, match the
name and current Tailscale address in its app with the candidate, then
verify the ID. Stop on any ambiguity. Only IDs grant access. A reused name,
address or tag does not transfer a grant.

| On this host | iPhone | Incoming desktop | Outgoing host |
| --- | --- | --- | --- |
| Laptop | Verified phone | None | Homelab |
| Homelab | Verified phone | Laptop | None |

Enable sharing on both, apply the selections, then add the homelab URL on
the laptop. Add each URL separately on the phone. Both incoming devices
can read and answer. Only the selected phone can register for notifications.

For headless setup, run `hdeck network set builtin-devices`, then
`hdeck network status`. Verify `local_id`, `local_tailnet` and the candidate
IDs. The list shows up to 50 devices. For a device outside the list, use
its independently verified stable ID with the CLI. The helper checks it
against the live map. Replace placeholders in the examples below. Each
set replaces all grants. Repeat the exact command to retry without
invalidating the phone registration.

```sh
# Laptop
hdeck network set builtin-devices --self LAPTOP --tailnet SUFFIX --share --phone PHONE --target LAB
# Homelab
hdeck network set builtin-devices --self LAB --tailnet SUFFIX --share --phone PHONE --reader LAPTOP
```

Remove a selection and apply to revoke it. Use **reconnect and refresh devices**
to update the list without clearing grants. Leaving this mode clears its grants. Verify
replacements explicitly. Before switching from owner-only sharing or changing phones, disable push on the old
phone or follow the [slot reset procedure](NATIVE-PUSH.md). Turning off
sharing, clearing grants, removing the phone or leaving
this mode invalidates its push registration. Even the same phone needs
fresh enrollment. If you did not disable push before revocation, reset the
old slot on the host first. A retry with unchanged settings keeps grants.

## Modes and permissions

| Connection | What runs | What others can reach |
| --- | --- | --- |
| This computer only | Local dashboard, the default | No peer or custom listener |
| Built-in Tailscale | The bundled helper joins as a separate device | When shared, the inbox API on HTTPS port 443 |
| Selected Tailscale devices | The same bundled helper with individual device grants | Only the selected phone and incoming desktop can use the shared inbox on port 443 |
| This computer’s Tailscale | Existing Tailscale installation and CLI | When shared, the inbox API on the machine’s tailnet IPv4 address, HTTPS port 7420 |
| Existing configuration | The listener defined by your bind, TLS and public URL settings | The full web dashboard under your existing network rules |

For sharing, enable MagicDNS and HTTPS certificates in your tailnet. Use a
device name suitable for public certificate records. Allow the chosen port in
your tailnet policy. A change of system account or Tailscale device requires
an explicit sharing choice again, even after a restart. Verify the account
before selecting **retry**. System mode needs permission to run `tailscale status`,
`whois` and, for sharing, `cert`. A tagged machine or a different account
cannot use owner-only sharing. If the network is unavailable, the local
dashboard stays open. Select **retry** or switch to local.

**Owner-only sharing grants all reachable, untagged devices owned by the same Tailscale
user access to this host’s inbox.** The list of added hosts controls where
the client connects. Removing a host clears that client’s association.
Turn sharing off at the source to stop serving. Other hosts cannot fetch
your peer list, proxy requests to another peer or change network settings.
The local console trusts processes on this computer. Use it on a trusted
single-user machine and keep its loopback address out of reverse proxies.

The peer API serves `/api/v1/inbox`, `/api/v1/reports/{project}/{run}`
and `/api/v1/alerts/{project}/{id}`. A host configured for
[native push](NATIVE-PUSH.md) also accepts registration and removal of
one phone at `POST /api/v1/device`. Item writes can answer open questions and
acknowledge, comment on, resolve or reopen alerts. They require the host ID,
current version and a request ID. Answers trigger existing configured response
notifications. Clients record a stable host ID on initial connection and
reject a different host at that address. To replace a host, verify its new
address, remove the old entry and add the new one.

## Command line

Use the running service for changes. Each selection replaces the previous one.
Use `--share` explicitly to accept incoming connections.

```sh
hdeck network status
hdeck network set builtin --hostname hdeck-lab --share
hdeck network set system
hdeck network add https://hdeck-lab.example.ts.net
hdeck network remove HOST_ID
hdeck network set local
hdeck doctor
```

For headless sign-in, run `hdeck open --print` and forward that loopback
port over SSH using the same port locally. Open the printed URL and select
Hosts. The CLI keeps the one-time sign-in link out of logs.

Switching off built-in Tailscale stops the helper and preserves its identity.
After switching away, `hdeck network forget --confirm` erases only that
helper's local state. Remove its device record separately in Tailscale.
The system installation, reports and responses stay in place.

## Upgrades and the web app

The first run preserves an existing custom listener. It gets a separate
loopback console on a free port. Use `hdeck open` to find it. Network state
lives under `connect/` beside config.json. Keep it private and unique to each
host. Editing config.json never silently changes an existing mode. Restart
after editing bind or TLS and choose **Existing configuration** or run
`hdeck network set custom` to restore the full listener.

The existing PWA and Web Push use the full HTTPS dashboard. Switching away
from that listener removes access at its old address. Existing notification
destinations and configured public URLs are preserved. Review those settings
separately if you want to stop notifications. The native companion refreshes
directly. Its optional development notifications use each host's own Apple
push credentials and work with owner-only sharing or the selected phone.

### Opening a notification

The web dashboard uses the host that sent the notification. An alert opens
its exact thread, including a resolved one. A decision link carries the
question's block ID, so reordering the report keeps the same destination.
If the question was removed, the link opens the report without selecting a
replacement. Older links still open their original dashboard pages.

For a native banner, the phone checks the original saved host and looks up
an opaque reference in its live inbox. It shows the current item only if the
match is unique. The [iPhone trial](../ios/README.md#run-the-automated-trial)
exercises navigation with simulated banners. Opening a notification never
answers a question or acknowledges an alert.
