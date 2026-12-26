"""Check portable outputs and the doctor command using two fresh native projects."""
import hashlib
import json
import os
from pathlib import Path
import shutil
import socket
import subprocess
import sys
from tempfile import TemporaryDirectory
from time import monotonic, sleep
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen

ROOT = Path(__file__).resolve().parents[2]
SECRET = "GROOT_ARTIFACT_PROBE_722CA"


def digest(data):
    return hashlib.sha256(data).hexdigest()


def detached(work, source, manifest, language):
    # There is no source checkout, package installation or build tool in the target directory.
    entry = Path(manifest["entrypoint"]).relative_to("dist/app")
    output = work / ("release-" + language)
    shutil.copytree(source / "dist/app", output)
    with socket.socket() as reserved:
        reserved.bind(("127.0.0.1", 0))
        address = "127.0.0.1:" + str(reserved.getsockname()[1])
    cmd = [str(output / entry)]
    if language == "typescript":
        cmd.insert(0, str(Path(shutil.which("node")).resolve()))
    host_env = {"PATH": "/usr/bin:/bin", "GROOT_ADDR": address, "GROOT_ENV": "production"}
    with (work / ("host-" + language + ".log")).open("w+") as log:
        proc = subprocess.Popen(cmd, env=host_env, cwd=output, stdout=log, stderr=log)
        try:
            base = "http://" + address
            deadline = monotonic() + 15
            while True:
                try:
                    with urlopen(base + "/healthz", timeout=1) as response:
                        assert response.status == 200
                        break
                except URLError:
                    if proc.poll() is not None or monotonic() >= deadline:
                        log.seek(0)
                        raise AssertionError(f"{language} portable start: {log.read()[:600]}")
                    sleep(0.1)
            headers = {"Content-Type": "application/json"}
            request = Request(base + "/v1/shipping/quote", b'{"value":"parcel"}', headers)
            with urlopen(request, timeout=5) as response:
                assert json.load(response)["result"] == "parcel"
            for request in (base + "/openapi.json", Request(base + "/mcp", b"{}", headers)):
                try:
                    with urlopen(request, timeout=4) as response:
                        raise AssertionError(f"{language}: unexpected exposure {response.geturl()}")
                except HTTPError as err:
                    assert err.code == 404, f"{language} profile lost in detached deployment: {err}"
        finally:
            if proc.poll() is None:
                proc.terminate()
            try:
                proc.wait(timeout=10)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()
                raise


def verify(cli, work, language):
    env = {k: v for k, v in os.environ.items() if not k.startswith("GROOT_")}
    env.update(GOWORK="off", GROOT_FRAMEWORK=str(ROOT))
    app = work / ("release-src-" + language)
    subprocess.run([cli, "new", app.name, "--lang", language], cwd=work, env=env, check=True)

    def run(*args, fail=False, **overrides):
        p = subprocess.run([cli, *args], cwd=app, env={**env, **overrides},
                           capture_output=True, text=True, timeout=180)
        assert SECRET not in p.stdout + p.stderr, "deployment setting leaked"
        if fail != (p.returncode != 0):
            raise AssertionError(f"{language} {args} exit={p.returncode}\n{p.stdout[:600]}\n{p.stderr[:900]}")
        return p.stdout

    version = json.loads(run("version", "--json"))
    assert version["irVersions"] == ["1.0", "2.0"] and version["typescriptProtocolVersion"] == 1
    for kind in ("service", "http", "mcp"):
        run("generate", kind, "shipping/quote")
    (app / "groot.yaml").write_text(
        f"version: 1\nname: {app.name}\nlanguage: {language}\ntransports:\n  mcp: {{ enabled: false }}\n"
    )
    run("wire")
    (app / ".env").write_text("GROOT_DEMO__TOKEN=" + SECRET + "\n")
    (app / "config/local.yaml").write_text("# " + SECRET + "\n")
    env["GROOT_DEMO__TOKEN"] = SECRET
    assert json.loads(run("doctor", "--json"))["valid"]
    (app / "dist").mkdir(exist_ok=True)
    unowned = app / "dist/README.custom"
    unowned.write_text("keep me")
    run("build")
    path = app / "dist/groot/manifest.json"
    original = path.read_bytes()
    manifest = json.loads(original)
    assert manifest["language"] == language and manifest["irVersion"] == "2.0"
    assert manifest["cliVersion"] == version["cliVersion"]
    assert manifest["project"] == app.name
    assert manifest["entrypoint"] in manifest["files"]
    assert {"dist/groot/ir.json", "dist/groot/errors.json", "dist/contracts/manifest.json"} <= set(manifest["files"])
    assert (app / "dist/groot/ir.json").is_file()
    assert unowned.read_text() == "keep me"
    for name, checksum in manifest["files"].items():
        file = app / name
        assert file.resolve().is_relative_to((app / "dist").resolve()), name
        assert not file.is_symlink() and ".env" not in file.parts
        data = file.read_bytes()
        assert digest(data) == checksum, name
        assert SECRET.encode() not in data, name + " contains secret"
        if name.startswith(("dist/groot/", "dist/contracts/")):
            assert str(work).encode() not in data and str(ROOT).encode() not in data, name + " contains a build path"
    assert json.loads(run("doctor", "--json"))["valid"]
    run("build", GROOT_DEMO__TOKEN="a different deployment value")
    assert original == path.read_bytes(), "identical inputs produced different build metadata"
    detached(work, app, manifest, language)
    source = app / ("internal/shipping/app/quote.go" if language == "go" else "src/modules/shipping/app/quote.ts")
    before = source.read_bytes()
    source.write_bytes(before + b"\n// stale build check\n")
    run("doctor", fail=True)
    source.write_bytes(before)
    run("doctor")
    errors = app / "dist/groot/errors.json"
    errors.write_bytes(b"[]\n// handwritten edit")
    run("doctor", fail=True)
    run("build", fail=True)
    assert errors.read_bytes().endswith(b"handwritten edit") and unowned.read_text() == "keep me"


def main():
    with TemporaryDirectory(prefix="groot-delivery-") as tmp:
        work = Path(tmp)
        cli = work / "groot"
        subprocess.run(["go", "build", "-o", cli, "./cmd/groot"], cwd=ROOT, check=True)
        for language in sys.argv[1:] or ("go", "typescript"):
            verify(cli, work, language)
            print(f"{language} portable delivery passed", flush=True)


if __name__ == "__main__":
    main()
