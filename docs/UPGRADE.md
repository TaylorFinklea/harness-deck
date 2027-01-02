# Upgrading an existing desktop

The core and optional Tailscale helper ship together. One Homebrew service
starts the core. The new build keeps existing data in place and adds a private
`connect/` directory beside the config.

**Check the old listener before any rollback.** Version 0.2.19 ignores
`connect/`. If you switched the new version to local-only, the old version may
still reopen the full dashboard on the configured interface. Review `bind`,
`tls` and `public_url` before starting it.

## Rehearse without changing your install

From a checkout with the local release tag, Go, cached helper modules, OpenSSL
and Python 3.9 or later, run

```sh
python3 tests/upgrade.py
```

The rehearsal builds v0.2.19 and the candidate with the Go proxy disabled.
It uses synthetic data and loopback listeners in disposable homes. Add
`--keep` to retain the fixtures. It never runs Homebrew.

- A local install keeps its port, settings, project visibility, central and
  in-project reports, answer history and acknowledged alert with its comment.
  The check compares files, runs doctor, opens the dashboard over HTTP and
  confirms the new answer lands in the project.
- The old binary can read that answer. Upgrading again preserves the host ID.
  Restoring the original snapshot demonstrates how newer answers are lost.
- A second install uses a temporary HTTPS certificate. The existing listener
  survives the upgrade, with a separate private loopback console. Switching
  to local closes the old listener. Rollback reopens it. Upgrading again
  restores the local choice and original identity.

## Before the live upgrade

Pause agent publishing and stop the service. Make a private backup and check
it before proceeding. Locate the active config first. It may be under
`$XDG_CONFIG_HOME` or specified by `$HARNESS_DECK_CONFIG`. Check `central_dir`,
`alerts.dir`, external certificate paths and every project's `.harness/`.
Answers live next to their reports. A backup of only the central directory
will miss project answers.

For a default installation with existing config and data, adapt this example
to include any custom paths and one uniquely named copy per project.

```sh
brew services stop harness-deck
(
  set -e
  umask 077
  backup=$(mktemp -d "$HOME/hdeck-backup.XXXXXXXX")
  echo "$backup"
  cp -Rp "$HOME/.config/harness-deck" "$backup/config"
  cp -Rp "$HOME/.harness" "$backup/harness"
  # cp -Rp "$HOME/git/PROJECT/.harness" "$backup/PROJECT.harness"
)
```

Keep a known-good copy of the previous release for rollback. The tap tracks
the latest formula. Check for [obsolete service units](SETUP.md#4-install-persistence)
before restarting.

## Once the new release is available

```sh
brew upgrade harness-deck
brew services restart harness-deck
hdeck doctor
hdeck open
```

Read every doctor result. If the service is still starting, wait a second and
retry once. Verify your projects, history and alerts before resuming agents.
In **Hosts**, the default loopback install starts in **This computer only**.
A custom bind, TLS or public URL starts in **Existing configuration** and
`hdeck open` finds the independent console. See [network modes](HOSTS.md)
before changing access.

A report that awaits review can ask something again that you answered before. That
is so if it was written since your answer, or if two of its questions share an id,
because then an older answer does not say what it was given to.

## Roll back if needed

Stop the new service and save a second backup of the current data. Check
the listener as described above. Run the retained release in the foreground
under the same user and configuration.

```sh
brew services stop harness-deck
/path/to/v0.2.19/harness-deck serve
```

The rehearsal needed no restore for a binary rollback. Restore files only
when you mean to discard later changes. Preserve this computer's private
`connect/` directory, including its host identity, peer list and any built-in
Tailscale state. Never share it across hosts. A changed identity breaks
existing pins. Stop the foreground process before restarting the service.

Releases before v0.4.0 do not keep the question with each answer (`asked` in
`responses.json`). Mind this before you answer anything with one of them:

- They show an answer as valid also if its question has changed since. An
  approval of "Approve staging?" then stands under "Approve production?".
- They drop the saved questions from a file when they record an answer there.
  After you upgrade again, a report that still awaits review and was written
  since then asks those questions once more. In a report that is closed by then,
  the old answer counts for the changed question.
- They make `responses.json` readable for other accounts on this computer when
  they record an answer, even if you had made it private. If that matters to you,
  close the folder that holds your reports first, for example with
  `chmod 700 ~/.harness`.

So before you go back, answer or close every report that says an answer was
given to other words. If you went back without that, look through the reports
that you answered in the meantime, and do not rely on their older approvals.

## Packaging checks

The rehearsal checks the formula inputs. To inspect generated output, use a
disposable checkout with an empty `dist/` and no signing credentials.
The snapshot skips signing and notarization explicitly. Both are required
when publishing a release.

```sh
goreleaser check
goreleaser release --snapshot --skip=before,sign,notarize,publish
find dist -name harness-deck.rb
```

GoReleaser 2.20.6 returns 2 for the deprecated `brews` setting. Keep the
formula until a replacement preserves both executables, the `hdeck` alias and
one `brew services` entry running `harness-deck serve`. Verify Ruby syntax and
compare all four archive hashes and contents against the formula. These
checks leave the live Homebrew upgrade, service restart, signing, notarization,
firewall and Tailscale access unverified.
