"""Host side of the Simulator-only XCUITest. No control API runs on the network."""
import hashlib
import json
import subprocess
import time


def exercise(arguments, root, device, hosts, bundle):
    laptop, lab = hosts["laptop"], hosts["homelab"]

    def snapshot():
        return {p: hashlib.sha256(p.read_bytes()).digest()
                for host in hosts.values() for folder in (host.reports, host.home / "alerts")
                for p in folder.rglob("*.json")}

    def push(host, title, kind, item, block=None):
        target = {"host_id": host.id, "kind": kind, "project": "atlas", "id": item}
        if block:
            target["block_id"] = block
        payload = {"aps": {"alert": {"title": title, "body": "Open Harness Deck"}}, "hdeck": target}
        subprocess.run(["xcrun", "simctl", "push", device, bundle, "-"],
                       input=json.dumps(payload), text=True, check=True)

    original = snapshot()
    alert = next((laptop.home / "alerts/atlas").glob("*.json")).stem

    def unchanged():
        if snapshot() != original:
            raise RuntimeError("Opening or cancelling changed a host store")

    def verify(state, answers):
        record = json.loads((laptop.home / "alerts/atlas" / (alert + ".json")).read_text())
        if record["state"] != state or record["count"] != 2:
            raise RuntimeError(f"Expected {state} after two occurrences")
        for host in hosts.values():
            path = host.reports / "atlas/region/responses.json"
            got = json.loads(path.read_text())["responses"] if path.exists() else {}
            if {k: v["value"] for k, v in got.items()} != answers.get(host, {}):
                raise RuntimeError(f"Wrong answers on {host.home.name}")

    def sleep_laptop():
        verify("acked", {laptop: {"region": "South ridge"}})
        laptop.stop()

    actions = {
        "warm": lambda: push(lab, "Review map", "report", "region", "region"),
        "cold": lambda: push(laptop, "Review backup", "alert", alert),
        "unchanged": unchanged,
        "repeat": laptop.alert,
        "stale": lambda: verify("open", {}),
        "cancel": lambda: verify("acked", {}),
        "sleep": sleep_laptop,
        "secondTap": lambda: push(lab, "Choose a trail", "report", "region", "region"),
        "finish": lambda: verify("acked", {laptop: {"region": "South ridge"}, lab: {"region": "North loop"}}),
        "wake": laptop.start,
    }
    # Only the test runner knows this per-run directory. Messages carry no
    # commands, arguments or paths from the app or the notification.
    result = root / "Trial.xcresult"
    command = arguments + ["-quiet", "-scheme", "DeckTrial", "-parallel-testing-enabled", "NO",
                           "-resultBundlePath", result, "test"]
    with subprocess.Popen(command, cwd=root / "ios") as process:
        try:
            while process.poll() is None:
                for name in list(actions):
                    if (root / name).is_file():
                        actions.pop(name)()
                        (root / (name + ".done")).touch()
                time.sleep(0.15)
            if process.returncode or actions:
                if result.exists():
                    subprocess.run(["xcrun", "xcresulttool", "get", "test-results", "summary", "--path", result])
                raise RuntimeError(f"Simulator UI checks failed. Remaining steps: {list(actions)}")
        finally:
            if process.poll() is None:
                process.terminate()
    print("Simulator UI checks passed.")
