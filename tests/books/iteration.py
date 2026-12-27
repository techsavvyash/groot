"""Change one rule live in a fresh Books app and verify both transports."""
import argparse
from http.client import HTTPConnection
import json
import os
from pathlib import Path
import signal
import socket
import subprocess
import sys
from tempfile import TemporaryDirectory
from time import monotonic, sleep

sys.dont_write_bytecode = True
from parity import MCP, PREVIEW, http


def exercise(cli, lang, work):
    env = {k: v for k, v in os.environ.items() if not k.startswith(("GROOT_", "PG"))}
    start = monotonic()
    name = "price-" + lang
    subprocess.run([cli, "new", name, "--template", "books", "--lang", lang],
                   cwd=work, env=env, check=True, timeout=240)
    project = work / name
    go = lang == "go"
    rule = project / ("internal/invoices/domain/price.go" if go else "src/modules/invoices/domain/price.ts")
    original = rule.read_text()
    assert original.count("subtotal / 20") == 1
    updated = original.replace("subtotal / 20", "subtotal / 10")
    invalid = (original.replace('import "errors"', 'import "errors"\nimport _ "net/http"')
               if go else 'import { readFileSync } from "node:fs"\nexport const forbidden = readFileSync\n' + original)
    assert invalid != original

    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        addr = "127.0.0.1:%d" % listener.getsockname()[1]
    env["GROOT_ADDR"] = addr
    log = work / "dev.log"
    new = monotonic()
    with log.open("wb") as stream:
        proc = subprocess.Popen([cli, "dev"], cwd=project, env=env, stdout=stream, stderr=stream, start_new_session=True)

    def wait_for(label, condition, initial=False):
        deadline = monotonic() + 240
        while monotonic() < deadline and proc.poll() is None:
            try:
                if initial:
                    # The proxy binds before its first build is ready.
                    conn = HTTPConnection(addr, timeout=4)
                    try:
                        conn.request("GET", "/readyz")
                        status = conn.getresponse().status
                    finally:
                        conn.close()
                    if status == 503:
                        sleep(.25)
                        continue
                    assert status == 200, status
                result = http(addr, PREVIEW, {"quantity": 12, "unit_price_paise": 10000})
                assert result["subtotal_paise"] == 120000
                assert result["total_paise"] + result["discount_paise"] == 120000
                assert result["total_paise"] in (114000, 108000), result
                if condition(result["total_paise"]):
                    return
            except OSError:
                if not initial:
                    raise
            sleep(.25)
        raise AssertionError(f"{lang}: {label} failed, status {proc.poll()}")

    try:
        wait_for("startup", lambda total: total == 114000, initial=True)
        ready = monotonic()
        MCP(addr).plan(12, 10000, 3, [38000] * 3)
        # An agent introduces a forbidden dependency that still compiles.
        # The old HTTP and MCP implementations must remain usable.
        rule.write_text(invalid)
        wait_for("architecture rejection", lambda total: total == 114000 and "kept the active revision" in log.read_text())
        assert "GRT101" in log.read_text()
        MCP(addr).plan(12, 10000, 3, [38000] * 3)
        edit = monotonic()
        rule.write_text(updated)
        wait_for("pricing change", lambda total: total == 108000)
        MCP(addr).plan(12, 10000, 3, [36000] * 3)
        print(f"Books {lang}: new {new - start:.1f}s, ready {ready - new:.1f}s, "
              f"GRT101 protected the previous revision, both adapters updated in {monotonic() - edit:.1f}s", flush=True)

        # A revision that rolls pricing back must still pass the model and
        # contract gates. Keep one fault present until the next is on disk.
        model = rule.parent.parent / "groot.model.yaml"
        valid = model.read_text()
        marker = "operationId: operation:invoices/preview\n"
        assert marker in valid
        model.write_text(valid.replace(marker, "operationId: operation:invoices/no-such-operation\n", 1))
        rule.write_text(original)

        def still_discounted(total, diagnostic):
            assert total == 108000, f"{lang} promoted an invalid candidate"
            return diagnostic in log.read_text()

        wait_for("invalid workflow", lambda total: still_discounted(total, "no-such-operation"))
        MCP(addr).plan(12, 10000, 3, [36000] * 3)
        contract = project / "api/openapi.json"
        reviewed = contract.read_bytes()
        contract.write_bytes(b"{}\n")
        model.write_text(valid)
        wait_for("contract drift", lambda total: still_discounted(total, "api/openapi.json is missing or stale"))
        MCP(addr).plan(12, 10000, 3, [36000] * 3)
        if not go:
            package = project / "package.json"
            previous = package.read_bytes()
            manifest = json.loads(previous)
            manifest["scripts"]["posttypecheck"] = (
                "node -e \"require('node:fs').writeFileSync('api/openapi.json','{}')\""
            )
            package.write_text(json.dumps(manifest))
        contract.write_bytes(reviewed)
        if not go:
            wait_for("posttypecheck mutation", lambda total: still_discounted(total, "typecheck changed a checked input"))
            assert contract.read_bytes() == reviewed
            MCP(addr).plan(12, 10000, 3, [36000] * 3)
            package.write_bytes(previous)
        wait_for("source restored", lambda total: total == 114000)
        MCP(addr).plan(12, 10000, 3, [38000] * 3)
        print(f"Books {lang}: live workflow and contract drift rejected, pricing restored", flush=True)
    except BaseException:
        print(log.read_text()[-1800:], file=sys.stderr)
        raise
    finally:
        if proc.poll() is None:
            proc.send_signal(signal.SIGINT)
        try:
            proc.wait(timeout=30)
        except subprocess.TimeoutExpired:
            os.killpg(proc.pid, signal.SIGKILL)
            proc.wait()
            raise
    assert proc.returncode == 0, (proc.returncode, log.read_text()[-1000:])


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cli", type=Path, required=True)
    parser.add_argument("--language", choices=["go", "typescript", "both"], default="both")
    args = parser.parse_args()
    for language in ["go", "typescript"] if args.language == "both" else [args.language]:
        with TemporaryDirectory(prefix="groot-books-edit-") as directory:
            exercise(args.cli.resolve(strict=True), language, Path(directory))
