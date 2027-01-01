"""Run the commands and file replacements straight from both published quickstarts."""
import argparse
import json
import os
from pathlib import Path
import re
import shlex
import signal
import socket
import subprocess
from tempfile import TemporaryDirectory
import time

ROOT = Path(__file__).resolve().parents[2]


def blocks(text, language):
    return re.findall(r"^```" + language + r"\n(.*?)^```$", text, re.M | re.S)


def quickstart(work, cli, language):
    go = language == "go"
    page = (ROOT / "docs" / f"quickstart-{language}.md").read_text()
    install, create, generate, serve, request, finish = blocks(page, "sh")
    # Verify the installer against the guide. Use the supplied CLI to avoid replacing
    # anything on a developer's PATH while exercising the remaining commands.
    install_guide = (ROOT / "docs/quickstart.md").read_text()
    command, check = install.strip().splitlines()
    assert command + "\n" in blocks(install_guide, "sh")
    assert check == "groot version"
    before, after = [json.loads(body) for body in blocks(page, "json")]
    route, = blocks(page, "text")
    rule, test = blocks(page, "go") if go else (blocks(page, "typescript")[0], blocks(page, "javascript")[0])
    destinations = re.findall(r"\*\*`([^`]+)`\*\*", page)
    assert len(destinations) == 2, destinations
    env = {k: v for k, v in os.environ.items() if not k.startswith("GROOT_")}
    env["GOWORK"] = "off"
    cwd = work

    def run(script):
        nonlocal cwd
        output = ""
        for line in script.strip().splitlines():
            cmd, *args = shlex.split(line)
            if cmd == "cd":
                cwd = work / args[0]
                assert cwd.parent == work and cwd.is_dir()
                continue
            assert cmd in {"groot", "npm", "go"}, cmd
            result = subprocess.run([cli if cmd == "groot" else cmd, *args],
                                    cwd=cwd, env=env, capture_output=True, text=True, timeout=300)
            if result.returncode:
                raise AssertionError(f"{line}\n{result.stdout[-1000:]}\n{result.stderr[-1000:]}")
            output = result.stdout
        return output

    run(check)
    run(create)
    assert route.strip() in run(generate)
    source, tests = [cwd / name for name in destinations]
    assert source.is_file() and tests.is_file()
    assert serve.strip() == "groot dev"
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        addr = "127.0.0.1:" + str(sock.getsockname()[1])
    cmd = shlex.split(request.replace("\\\n", " ").replace("127.0.0.1:8080", addr))
    assert cmd[0] == "curl" and any(arg.startswith(f"http://{addr}/") for arg in cmd)
    log = work / f"{language}.log"

    def expect(body):
        deadline = time.monotonic() + 150
        while proc.poll() is None and time.monotonic() < deadline:
            response = subprocess.run(cmd, capture_output=True, timeout=8)
            if response.returncode == 0 and json.loads(response.stdout) == body:
                return
            time.sleep(.4)
        raise AssertionError(f"Expected {body} after following {language} quickstart\n{log.read_text()[-1600:]}")

    with log.open("w") as out:
        proc = subprocess.Popen([cli, "dev"], cwd=cwd, env={**env, "GROOT_ADDR": addr},
                                stdout=out, stderr=subprocess.STDOUT, start_new_session=True)
        try:
            expect(before)
            source.write_text(rule)
            expect(after)
            mcp = (ROOT / "docs/mcp.md").read_text().split("## Call a tool\n", 1)[1].split("\n## ", 1)[0]
            client = "\n".join(blocks(mcp, "sh")).replace("127.0.0.1:8080", addr)
            reply = subprocess.check_output(["bash", "-euo", "pipefail", "-c", client],
                                            cwd=cwd, env=env, timeout=20, text=True)
            assert json.loads(reply)["result"]["structuredContent"] == after, reply
            validation = (ROOT / "docs/validation.md").read_text()
            malformed = blocks(validation, "sh")[0].replace("\\\n", " ").replace("127.0.0.1:8080", addr)
            bad = subprocess.check_output(shlex.split(malformed), timeout=10, text=True)
            header, body = bad.split("\n\n", 1)
            assert header.split()[1] == ("422" if go else "400"), header
            assert json.loads(body) == json.loads(blocks(validation, "json")[0])
        finally:
            if proc.poll() is None:
                proc.terminate()
            try:
                proc.wait(timeout=30)
            except subprocess.TimeoutExpired:
                os.killpg(proc.pid, signal.SIGKILL)
                proc.wait()
    tests.write_text(test)
    run(finish)
    assert (cwd / "dist/app" / ("service" if go else "index.js")).is_file()
    print(f"{language} quickstart passed from Markdown, including HTTP, MCP, validation, reload, tests and build", flush=True)

    # Continue in the very same project. Both transports must still bind to
    # the refactored service and the optional exercise should produce GRT101.
    domain = (ROOT / "docs/domain.md").read_text()
    paths = re.findall(r"\*\*`([^`]+)`\*\*", domain)
    price, service, boundary = (cwd / path for path in paths if path.endswith(".go" if go else ".ts"))
    assert service == source and price.parent == boundary.parent and not boundary.exists()
    calculate, execute, forbidden = blocks(domain, language)
    verify, reject, explain = blocks(domain, "sh")
    price.parent.mkdir(exist_ok=True)
    price.write_text(calculate)
    service.write_text(execute)
    run(verify)
    boundary.write_text(forbidden)
    assert reject.strip() == "groot check --json"
    failed = subprocess.run([cli, "check", "--json"], cwd=cwd, env=env, text=True,
                            capture_output=True, timeout=120)
    assert failed.returncode != 0, f"{language} accepted a transport import in the domain"
    assert any(item["rule"] == "GRT101" and item["file"] == boundary.relative_to(cwd).as_posix()
               and item["chain"] and item["remediation"] for item in json.loads(failed.stdout)), failed
    assert "GRT101" in run(explain)
    boundary.unlink()
    assert json.loads(run(reject)) == []
    print(f"{language} domain refactor, architecture diagnostic and recovery passed", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cli", type=Path, required=True)
    args = parser.parse_args()
    with TemporaryDirectory(prefix="groot-guides-") as directory:
        for lang in ("go", "typescript"):
            quickstart(Path(directory), args.cli.resolve(strict=True), lang)
