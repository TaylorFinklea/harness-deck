"""Run two isolated Decks and a separately bundled iPhone Simulator app."""
import argparse
from datetime import datetime, timezone
import http.client
import json
from pathlib import Path
import re
import shutil
import socket
import subprocess
import tempfile
import time

IOS = Path(__file__).resolve().parent
BUNDLE = "dev.finklea.harnessdeck.trial"


def run(*args, **kwargs):
    return subprocess.check_output(args, text=True, **kwargs).strip()


class Console:
    """One private home per host, with no real projects, hooks or push destinations."""
    def __init__(self, binary, home):
        self.binary, self.home = binary, home
        self.process = None
        self.id = None
        home.mkdir()
        self.reports = home / "reports"
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            self.port = sock.getsockname()[1]
        self.origin = f"http://127.0.0.1:{self.port}"
        config = home / "config.json"
        config.write_text(json.dumps({
            "bind": "127.0.0.1", "port": self.port,
            "central_dir": str(self.reports), "alerts": {"dir": str(home / "alerts")},
        }))
        self.env = {"HOME": str(home), "HARNESS_DECK_CONFIG": str(config), "PATH": "/usr/bin:/bin"}

    def cli(self, *args):
        return run(self.binary, *args, cwd=self.home, env=self.env)

    def request(self, path, body=None):
        conn = http.client.HTTPConnection("127.0.0.1", self.port, timeout=3)
        try:
            conn.request("POST" if body is not None else "GET", path,
                         None if body is None else json.dumps(body),
                         {"X-Hdeck-Local": "1", "Content-Type": "application/json"})
            response = conn.getresponse()
            if response.status != 200:
                raise RuntimeError(f"{path} returned HTTP {response.status}")
            return json.load(response)
        finally:
            conn.close()

    def start(self):
        if self.process is not None:
            return
        state = self.home / "connect"
        # Go writes this file only after binding. A previous run may have
        # left one behind when terminated. Never probe a port we lost.
        port_file = state / "port"
        port_file.unlink(missing_ok=True)
        with (self.home / "serve.log").open("a") as log:
            self.process = subprocess.Popen([self.binary, "serve"], cwd=self.home, env=self.env,
                                            stdin=subprocess.DEVNULL, stdout=log, stderr=log)
        for _ in range(100):
            if self.process.poll() is not None:
                break
            try:
                if int(port_file.read_text()) != self.port:
                    raise RuntimeError("Unexpected trial console port")
                identity = json.loads((state / "network.json").read_text())["host_id"]
                if not re.fullmatch("[0-9a-f]{32}", identity) or self.id not in (None, identity):
                    raise RuntimeError("Trial console identity changed")
                info = self.request("/api/local/network")
            except OSError:
                time.sleep(0.05)
                continue
            if (self.process.poll() is not None or info["host_id"] != identity
                    or info["mode"] != "local" or info.get("share")):
                raise RuntimeError("Expected the private local-only trial console")
            self.id = identity
            print(f"{self.home.name} online at {self.origin}", flush=True)
            return
        raise RuntimeError("Could not start the disposable console. Try running the trial again.")

    def stop(self):
        if self.process is not None:
            self.process.terminate()
            self.process.wait(timeout=10)
            self.process = None
            print(f"{self.home.name} offline", flush=True)

    def alert(self):
        self.cli("alert", "raise", "--project", "atlas", "--key", "nightly-backup",
                 "--title", "Nightly backup failed", "--source", "backup-check",
                 "--detail", "The archive failed its checksum. The previous backup is still available.")

    def seed(self, testing=False):
        def report(key, title, status, blocks):
            path = self.reports / "atlas" / key / "report.json"
            path.parent.mkdir(parents=True)
            path.write_text(json.dumps({
                "schema": "harness-deck/report@1", "id": key, "project": "atlas",
                "harness": "codex" if self.home.name == "Laptop" else "claude-code",
                "kind": "review" if status != "done" else "progress", "status": status, "title": title,
                "created": datetime.now(timezone.utc).isoformat(), "blocks": blocks,
            }))
            self.cli("validate", path)

        report("tiles", "Map tiles verified", "done", [
            {"type": "prose", "markdown": "## Coverage\n- **128 tiles** passed checksum verification.\n- No missing routes.\n\n```\nverify --all\n```"}])
        questions = []
        if testing and self.home.name == "Homelab":
            questions.append({"type": "ask", "id": "survey", "mode": "yesno", "prompt": "Run the survey?"})
        report("region", "Choose the first offline map", "awaiting-review", questions + [
            {"type": "prose", "markdown": "Only one region fits in the first download. Both can be added later."},
            {"type": "ask", "id": "region", "mode": "choice", "prompt": "Which trail should we ship first?",
             "options": ["North loop", "South ridge"]}])
        if self.home.name == "Laptop":
            self.alert()


def simulator(device):
    if not device:
        name = "Harness Deck Trial"
        runtimes = json.loads(run("xcrun", "simctl", "list", "devices", "available", "-j"))["devices"]
        device = next((d["udid"] for runtime, devices in runtimes.items() if ".iOS-" in runtime
                       for d in devices if d["name"] == name), None)
        if not device:
            device = run("xcrun", "simctl", "create", name, "com.apple.CoreSimulator.SimDeviceType.iPhone-15-Pro")
    run("xcrun", "simctl", "bootstatus", device, "-b")
    return device


def stage_project(root, hosts):
    # Stage XcodeGen input outside the checkout. A normal build has no trial resource.
    stage = root / "ios"
    shutil.copytree(IOS / "HarnessDeck", stage / "HarnessDeck")
    shutil.copytree(IOS / "Packages", stage / "Packages",
                    ignore=shutil.ignore_patterns(".build", ".swiftpm", ".git"))
    shutil.copy(IOS / "project.yml", stage)
    shutil.copytree(IOS / "DeckTrialUITests", stage / "DeckTrialUITests")
    (stage / "HarnessDeck/Trial.json").write_text(json.dumps({
        key: {"port": host.port, "id": host.id} for key, host in hosts.items()
    }))
    return stage


def build(root, device, hosts, testing):
    stage = stage_project(root, hosts)
    if testing:
        (stage / "DeckTrialUITests/Control.txt").write_text(str(root))
    run("xcodegen", "generate", cwd=stage)
    arguments = ["xcodebuild", "-project", "HarnessDeck.xcodeproj", "-configuration", "Debug",
                 "-destination", f"id={device}", "-derivedDataPath", root / "build",
                 f"DECK_APP_ID={BUNDLE}", "CODE_SIGNING_ALLOWED=NO"]
    if testing:
        from trial_checks import exercise
        exercise(arguments + ["INFOPLIST_KEY_CFBundleDisplayName=Deck Trial"], root, device, hosts, BUNDLE)
        return
    subprocess.run(arguments + ["-quiet", "-scheme", "HarnessDeck",
                                "INFOPLIST_KEY_CFBundleDisplayName=Deck Trial", "build"], cwd=stage, check=True)
    run("xcrun", "simctl", "install", device, root / "build/Build/Products/Debug-iphonesimulator/HarnessDeck.app")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--device", help="Existing disposable iPhone simulator UDID")
    parser.add_argument("--headless", action="store_true", help="Do not open Simulator.app")
    parser.add_argument("--test", action="store_true", help="Run automated Simulator UI checks and quit")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="hdeck-trial-") as tmp:
        root = Path(tmp).resolve()
        binary = root / "hdeck"
        run("go", "build", "-o", binary, "./cmd/harness-deck", cwd=IOS.parent)
        device = simulator(args.device)
        hosts = {}
        try:
            for name in ("Laptop", "Homelab"):
                host = Console(binary, root / name)
                hosts[name.lower()] = host
                host.seed(args.test)
                host.start()
            print("Building Deck Trial on", device, flush=True)
            build(root, device, hosts, args.test)
            if args.test:
                return
            if not args.headless:
                run("open", "-a", "Simulator", "--args", "-CurrentDeviceUDID", device)
            while True:
                try:
                    run("xcrun", "simctl", "launch", "--terminate-running-process", device, BUNDLE)
                except (OSError, subprocess.CalledProcessError):
                    print("Could not launch Deck Trial. Type relaunch to try again.", flush=True)
                print("Trial data:", root, flush=True)
                while True:
                    command = input("laptop|homelab start|stop|alert, relaunch, or quit > ").lower().split()
                    if command == ["quit"]:
                        return
                    if command == ["relaunch"]:
                        break
                    if len(command) != 2 or command[0] not in hosts:
                        continue
                    host = hosts[command[0]]
                    action = {"start": host.start, "stop": host.stop, "alert": host.alert}.get(command[1])
                    if action:
                        try:
                            action()
                        except (RuntimeError, subprocess.CalledProcessError) as error:
                            if command[1] == "start":
                                host.stop()
                            print(f"{host.home.name}: {error}", flush=True)
                            continue
                        print("Pull to refresh in the app.", flush=True)
        finally:
            for host in hosts.values():
                host.stop()


if __name__ == "__main__":
    try:
        main()
    except EOFError:
        pass
    except KeyboardInterrupt:
        raise SystemExit(130)
