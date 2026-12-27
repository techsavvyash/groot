"""The dev server must keep responding while a replacement is broken or starting."""
from pathlib import Path
import json
import os
import signal
import socket
import subprocess
import sys
from tempfile import TemporaryDirectory
from time import monotonic, sleep
from urllib.error import HTTPError, URLError
from urllib.request import Request, urlopen

ROOT = Path(__file__).resolve().parents[2]


def exercise(cli, work, lang):
    app = work / ("revision-" + lang)
    env = {k: v for k, v in os.environ.items() if not k.startswith("GROOT_")}
    env.update(GOWORK="off", GROOT_FRAMEWORK=str(ROOT))
    with socket.socket() as reservation:
        reservation.bind(("127.0.0.1", 0))
        port = reservation.getsockname()[1]
    env["GROOT_ADDR"] = f"127.0.0.1:{port}"
    subprocess.run([cli, "new", app.name, "--lang", lang], cwd=work, env=env, check=True)
    for kind in ("service", "http"):
        subprocess.run([cli, "generate", kind, "shipping/quote"], cwd=app, env=env, check=True)
    go = lang == "go"
    rule = app / ("internal/shipping/app/quote.go" if go else "src/modules/shipping/app/quote.ts")
    bootstrap = app / ("internal/bootstrap/application.go" if go else "src/bootstrap/application.ts")
    before = bootstrap.read_text()
    first_origin = "http://localhost:5173"
    next_origin = "http://localhost:5174"
    if go:
        before = before.replace("groot.Application{",
                                'groot.Application{CORS: &groot.CORS{AllowedOrigins: []string{"http://localhost:5173"}},', 1)
    else:
        before = before.replace("Groot.application({",
                                'Groot.application({ cors: { allowedOrigins: ["http://localhost:5173"] },', 1)
    bootstrap.write_text(before)
    original = rule.read_text()
    expression = "return value, ctx.Err()" if go else "Effect.succeed(value)"
    assert original.count(expression) == 1
    updated = original.replace(expression, 'return "new-" + value, ctx.Err()' if go else 'Effect.succeed("new-" + value)')
    endpoint = "http://" + env["GROOT_ADDR"] + "/v1/shipping/quote"
    logfile = work / (lang + ".log")

    def sample():
        req = Request(endpoint, b'{"value":"parcel"}', {"Content-Type": "application/json"})
        with urlopen(req, timeout=4) as resp:
            return json.load(resp)["result"]

    def browser(origin, result=None):
        headers = {"Origin": origin, "Sec-Fetch-Site": "cross-site", "Access-Control-Request-Method": "POST",
                   "Access-Control-Request-Headers": "content-type"}
        try:
            with urlopen(Request(endpoint, method="OPTIONS", headers=headers), timeout=4) as resp:
                assert result is not None and resp.status == 204
                assert resp.headers.get_all("Access-Control-Allow-Origin") == [origin]
        except HTTPError as err:
            assert result is None and err.code == 401 and "Access-Control-Allow-Origin" not in err.headers
            return
        req = Request(endpoint, b'{"value":"parcel"}', {"Origin": origin, "Sec-Fetch-Site": "cross-site",
                                                         "Content-Type": "application/json"})
        with urlopen(req, timeout=4) as resp:
            assert resp.headers.get_all("Access-Control-Allow-Origin") == [origin]
            assert json.load(resp)["result"] == result

    subprocess.run([cli, "wire"], cwd=app, env=env, check=True)
    marker = "GROOT_STARTUP_CONSTRUCTOR_PROBE"
    startup_file = rule.with_name("startup_probe.go") if go else rule
    if go:
        startup_file.write_text(f'package app\nimport "fmt"\nfunc init() {{ fmt.Println("{marker}") }}\n')
    else:
        startup_file.write_text(original + f'\nconsole.log("{marker}")\n')
    try:
        with socket.socket() as occupied:
            occupied.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            occupied.bind(("127.0.0.1", port))
            occupied.listen()
            blocked = subprocess.run([cli, "dev"], cwd=app, env=env,
                                     capture_output=True, text=True, timeout=20)
            assert blocked.returncode and "address already in use" in blocked.stderr, blocked.stderr
            assert marker not in blocked.stdout + blocked.stderr, "dev executed startup code before reserving the listener"
    finally:
        if go:
            startup_file.unlink()
        else:
            startup_file.write_text(original)

    with logfile.open("w") as out:
        proc = subprocess.Popen([cli, "dev"], cwd=app, env=env, stdout=out, stderr=out, start_new_session=True)

        def until(check, label, initial=False):
            deadline = monotonic() + 125
            while proc.poll() is None and monotonic() < deadline:
                try:
                    if check(sample(), logfile.read_text()):
                        return
                except (URLError, TimeoutError) as error:
                    if not initial:
                        raise AssertionError(f"{lang} dropped a request during {label}: {error}") from error
                sleep(0.2)
            raise AssertionError(f"{lang} {label} failed, exit {proc.poll()}\n{logfile.read_text()[-1500:]}")

        def still_healthy(value, logs, count):
            assert value == "parcel", f"invalid revision served: {value}"
            return logs.count("kept the active revision") >= count

        try:
            until(lambda v, _: v == "parcel", "first launch", initial=True)
            browser(first_origin, "parcel")
            browser(next_origin)
            rule.write_text(original + "\nthis is invalid syntax {\n")
            until(lambda v, logs: still_healthy(v, logs, 1), "compile error")
            startup = ('func init() { panic("candidate unavailable") }' if go
                       else 'throw new Error("candidate unavailable")')
            rule.write_text(updated + "\n" + startup + "\n")
            until(lambda v, logs: still_healthy(v, logs, 2), "candidate startup failure")
            pristine = bootstrap.read_text().replace(first_origin, next_origin)
            if go:
                waiting = pristine.replace("package bootstrap", 'package bootstrap\nimport "context"', 1)
                waiting = waiting.replace(
                    "groot.Application{", "groot.Application{Readiness: []groot.ReadyCheck{"
                    "func(context.Context) error { return context.DeadlineExceeded }},", 1)
            else:
                waiting = 'import { Effect } from "effect"\n' + pristine.replace(
                    "Groot.application({", 'Groot.application({ readiness: [Effect.fail("not ready")],', 1)
            # A live process with an unavailable dependency must never replace
            # the active revision, even if it responds 200 to /healthz.
            bootstrap.write_text(waiting)
            rule.write_text(updated)
            until(lambda v, logs: still_healthy(v, logs, 3) and "candidate did not become ready" in logs,
                  "dependency not ready")
            browser(first_origin, "parcel")
            browser(next_origin)
            bootstrap.write_text(pristine)
            until(lambda v, _: v == "new-parcel", "recovery after edit")
            browser(next_origin, "new-parcel")
            browser(first_origin)
            assert rule.read_text() == updated, "supervisor overwrote edited business logic"
            assert "activated a healthy revision" in logfile.read_text()
        finally:
            if proc.poll() is None:
                proc.terminate()
            try:
                proc.wait(timeout=22)
            except subprocess.TimeoutExpired:
                os.killpg(proc.pid, signal.SIGKILL)
                proc.wait()
                raise
    assert proc.returncode == 0, (lang, proc.returncode, logfile.read_text()[-320:])
    with socket.socket() as check:
        check.settimeout(1)
        assert check.connect_ex(("127.0.0.1", port)) != 0, "dev listener still open"
    assert not list(work.glob(".groot-stage-*")), "orphaned build stage"
    print(lang, "dev reload survived compiler, startup and readiness failure, switched CORS with the healthy revision and stopped", flush=True)


def main():
    with TemporaryDirectory(prefix="groot dev ") as temp:
        work = Path(temp)
        cli = work / "groot"
        subprocess.run(["go", "build", "-o", cli, "./cmd/groot"], cwd=ROOT, check=True)
        for language in sys.argv[1:] or ("go", "typescript"):
            exercise(cli, work, language)


if __name__ == "__main__":
    main()
