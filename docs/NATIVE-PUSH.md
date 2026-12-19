# Native iPhone push for development

Push is off by default. Each personal host can send to one opted-in iPhone
through Apple's sandbox. There is no relay. Web Push works independently.
Use a development build with the sandbox push entitlement and bundle ID
`dev.finklea.harnessdeck.companion`. Production and TestFlight tokens won't
work. Use only personal hosts and synthetic items for testing.

## Set up each host

1. Select the verified phone in device mode or enable owner-only sharing with built-in or system Tailscale as described
   in [Hosts](HOSTS.md). Verify that the phone can load this host's live
   inbox. Local mode and the legacy dashboard listener cannot enroll a phone.
2. Keep the APNs signing key outside repositories and synced directories.
   Use a private directory owned by the account running Harness Deck. The
   key must be an unencrypted PKCS#8 PEM P-256 private key in a `.p8` file.
3. Beside the active `config.json`, create a separate `apns.json` using a
   private editor. Use exactly these fields, replacing the placeholders.

   ```json
   {
     "team_id": "<10-character Apple team ID>",
     "key_id": "<10-character APNs key ID>",
     "key_path": "/absolute/private/path/to/provider.p8"
   }
   ```

   The default directory is `~/.config/harness-deck/`. An explicit
   `HARNESS_DECK_CONFIG` selects the directory of that file. Use mode
   `0700` for private directories and `0600` for both files, owned by
   the service account. Group or other access and file symlinks are
   rejected. Keep credentials out of commands, reports and logs. Missing
   or invalid files leave native push unavailable.
4. Restart Harness Deck, allow notifications on the phone and opt in for
   this host. With the host awake, create a new personal test approval.
   Check that the notification is generic and the tap opens the live
   question without answering it. Existing items won't produce a test push.

## Delivery and privacy

Only newly unanswered decisions and approvals on unarchived
`awaiting-review` reports and newly open critical alerts qualify. Escalating
an open alert to critical or reopening a resolved critical alert qualifies.
Acknowledged alerts, repeats, ordinary asks and quiet reports stay silent.
The watchers compare snapshots, so changes between polls can be missed.
The initial snapshot stays quiet. A file too damaged to identify at startup
can first appear as a new item when repaired. Previously identified items
stay quiet while a file is unreadable. Closing an item discards its pending
banner. A send that has already reached Apple cannot be recalled.

The server uses HTTP/2 to `api.sandbox.push.apple.com` with a fixed topic,
no proxy or redirects, a 32-item in-memory queue, a ten-second send deadline
and no application retries. Delivery is best effort. Apple receives the
device token, provider authorization, topic, timing and a generic alert with
the host pin and an opaque HMAC reference. Project names, questions, alert
text and links stay out of the payload. The reference grants no access.
A tap requires a fresh inbox from the original pinned host and one matching
live reference. An offline host or closed item cannot be opened from cache.

The owner API adds `push_version` to the inbox when available. A device
write must use the current version and host pin. A change consumes the
version. Confirming the same device and token leaves queued sends intact.
A conflict requires a fresh read and never permits taking over a
different device's slot. There is no registration read endpoint.

## Check a send locally

Open `/api/local/push-diagnostics` on the sending host’s loopback console
(for example, `http://127.0.0.1:7420/api/local/push-diagnostics` on a
default installation). This read-only view is unavailable through the
peer API or custom listener. Reading it never sends or retries a push.

Each host keeps the last 32 events in memory, oldest first. Restarting
clears them. If `provider_available` is false, native push did not initialize
and there will be no events. A true value alone does not confirm enrollment.
Use UTC time and category (report or critical alert) to find a test. Pair
attempts and results by the process-local attempt number.

- `skipped_*` gives the local reason an eligible item stopped before transport.
  `skipped_sharing_unavailable` includes a saved registration that no
  longer matches the current sharing owner.
- `attempted` marks the start of the HTTP request. It may still be in flight.
- `apple_accepted` means APNs returned HTTP 200. Device delivery, banner
  presentation and opening the item all remain unverified.
- `apple_rejected` means this request received a 4xx or 5xx response.
  Check the recorded status. Rate limiting (429) and server errors (5xx)
  can be temporary and do not invalidate the device registration.
  Deck does not retry. `transport_unknown` means
  there was no confirmed response. Other statuses are `unexpected_response`.

Startup backlog, items outside the interruption policy and changes missed
between polls do not enter the send path. An empty history cannot establish
what happened. No diagnostic contains an item identifier, text, token,
request URL, provider response body or raw error. Registration storage
remains separate.

## Disable, recover or revoke

- Turn off notifications for this host in the enrolled app while connected.
  This releases the slot and rotates its version. Switching sharing off
  pauses delivery and cancels pending work but keeps the slot. A push already
  accepted by Apple cannot be recalled.
- The service writes `connect/apns-device.json` atomically under its private
  network-state lock. Treat this plaintext file as a secret. It contains
  `host_id`, a random `version` and, while enrolled, an owner binding,
  `device_id`, `token` and random `ref_key`. A permanent token rejection
  clears the token and reserves the slot for the same device. Don't copy
  or restore this file between hosts.
- If the phone or its private device ID is lost, the sharing identity
  changes, or the state is damaged, stop Harness Deck. Verify the active
  config directory, remove only `connect/apns-device.json` and restart.
  Enroll the intended phone again. Leave `network.json` and the Tailscale
  state intact. Resetting the slot invalidates old versions and references.
- To disable the provider, stop the service, remove `apns.json` and the
  slot file and restart. For a compromised key, revoke it in the Apple
  Developer account and rotate it on every host using it. Removing a local
  copy alone leaves the Apple key valid.
