"""Run the four synthetic origin combinations on one Linux Docker engine.

Use a local, trusted image ID and an already verified static tunnelcheck
executable. No ports, existing containers, cloud credentials or routes are used.
"""

import argparse
import contextlib
import hashlib
import ipaddress
import os
from pathlib import Path
import re
import selectors
import signal
import stat
import subprocess
import sys
import time


def require(condition):
    if not condition:
        raise RuntimeError("fixture check failed")


def docker(*args):
    return subprocess.check_output(
        ["docker", *args], timeout=15, stderr=subprocess.DEVNULL
    ).decode().strip()


def run(binary, expected, image, subnet):
    info = binary.stat()
    require(binary.is_absolute() and binary.resolve() == binary and "," not in str(binary))
    require(stat.S_ISREG(info.st_mode) and 0 < info.st_size <= 64 << 20)
    require(info.st_mode & 0o007 == 0o005 and not info.st_mode & 0o6022)
    require(info.st_uid in (0, os.geteuid()) and info.st_nlink == 1)
    require(hashlib.sha256(binary.read_bytes()).hexdigest() == expected)
    require(re.fullmatch(r"sha256:[0-9a-f]{64}", image))
    require(docker("image", "inspect", "--format", "{{.Os}}:{{len .Config.Volumes}}", image) == "linux:0")
    require(subnet.prefixlen == 29 and any(
        subnet.subnet_of(ipaddress.IPv4Network(pool))
        for pool in ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16")
    ))
    fixture = "observer-origin-" + os.urandom(8).hex()
    label = "io.tailnet-observer.local=" + fixture
    server, connector = str(subnet[2]), str(subnet[3])

    def clean():
        for ident in docker("ps", "-aq", "--no-trunc", "--filter", "label=" + label).split():
            require(re.fullmatch("[0-9a-f]{64}", ident))
            # The process may already have exited and been removed by --rm.
            try:
                docker("stop", "--time", "3", ident)
            except subprocess.CalledProcessError:
                require(not docker("ps", "-aq", "--filter", "id=" + ident))
        for _ in range(30):
            if not docker("ps", "-aq", "--filter", "label=" + label):
                return
            time.sleep(0.1)
        raise RuntimeError("fixture still present")

    def command(ip, *args):
        flags = [
            "docker", "run", "--rm", "-i", "--pull=never", "--no-healthcheck",
            "--label", label, "--label", "traefik.enable=false", "--log-driver", "none",
            "--read-only", "--user", "65532:65532", "--cap-drop", "ALL", "--security-opt",
            "no-new-privileges", "--pids-limit", "64", "--memory", "192m", "--env",
            "GOMAXPROCS=2", "--network", fixture, "--ip", ip, "--mount",
            f"type=bind,src={binary},target=/observer-lab,readonly", "--entrypoint", "/observer-lab",
        ]
        if ip == server:
            flags += ["--tmpfs", "/tmp:rw,noexec,nosuid,nodev,uid=65532,gid=65532,mode=0700,size=48m"]
        return [*flags, image, *args]

    def exercise(case):
        start = command(server, "serve", server, connector,
                        "view.example.test", "upload.example.test", case)
        key = os.urandom(32)
        with subprocess.Popen(start, stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                              stderr=subprocess.DEVNULL, bufsize=0) as demo:
            try:
                require(demo.stdin.write(key) == len(key))
                with selectors.DefaultSelector() as poller:
                    poller.register(demo.stdout, selectors.EVENT_READ)
                    require(poller.select(timeout=15))
                envelope = demo.stdout.readline(8192)
                require(re.fullmatch(rb"[a-zA-Z0-9+/]{100,8190}\n", envelope))
                require(docker("network", "inspect", "--format",
                               "{{.Internal}}:{{len .Containers}}", network) == "true:1")
                result = subprocess.run(command(connector, "local"), input=key + envelope,
                                        timeout=25, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
                require(result.returncode == 0)
                require(demo.stdin.write(b"!") == 1)
                demo.stdin.close()
                require(demo.wait(timeout=10) == 0)
            finally:
                with contextlib.suppress(BrokenPipeError):
                    demo.stdin.close()
                clean()
        print("PASS", case, flush=True)

    network = docker("network", "create", "--driver", "bridge", "--internal",
                     "--subnet", str(subnet), "--label", label, fixture)
    require(re.fullmatch("[0-9a-f]{64}", network))
    try:
        for case in ("none", "web", "upload", "both"):
            require(docker("network", "inspect", "--format",
                           "{{.Internal}}:{{len .Containers}}", network) == "true:0")
            exercise(case)
    finally:
        clean()
        require(docker("network", "inspect", "--format",
                       '{{index .Labels "io.tailnet-observer.local"}}:{{len .Containers}}',
                       network) == fixture + ":0")
        docker("network", "rm", network)
        require(not docker("network", "ls", "-q", "--filter", "label=" + label))
        print("Temporary network and containers removed.", flush=True)


def interrupt(_signum, _frame):
    raise KeyboardInterrupt


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("sha256")
    parser.add_argument("image", help="immutable, trusted local image ID including sha256 prefix")
    parser.add_argument("subnet", type=ipaddress.IPv4Network, help="unused private /29 on this host")
    args = parser.parse_args()
    signal.signal(signal.SIGTERM, interrupt)
    try:
        run(args.binary, args.sha256, args.image, args.subnet)
    except (KeyboardInterrupt, RuntimeError, OSError, subprocess.SubprocessError, ValueError):
        sys.exit("Local fixture incomplete. Check Docker state and cleanup.")
