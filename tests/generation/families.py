"""Exercise generated multi-port bindings and configuration switches in a fresh app."""
import json
import os
import shutil
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

ROOT = Path(__file__).resolve().parents[2]
CHOOSE = "GROOT_PAYMENTS__REPOSITORY__PROVIDER"
FAMILY = "family:payments/repository"
GO_PROBE = '''package main

import (
    "os"
    "testing"
)

func TestSelectedGraph(t *testing.T) {
    file, err := os.OpenFile(os.Getenv("TEST_GRAPH_LOG"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
    if err != nil { t.Fatal(err) }
    defer file.Close()
    if _, err = file.WriteString(os.Getenv("GROOT_ENV")+" "+os.Getenv("GROOT_PAYMENTS__REPOSITORY__PROVIDER")+"\\n"); err != nil {
        t.Fatal(err)
    }
}
'''
TS_PROBE = '''import { appendFileSync } from "node:fs"
import { test } from "node:test"

test("records selected provider", () => {
  const env = process.env
  appendFileSync(env.TEST_GRAPH_LOG, env.GROOT_ENV + " " + env.GROOT_PAYMENTS__REPOSITORY__PROVIDER + "\\n")
})
'''


def check(cli, temp, lang):
    app = temp / ("matrix-" + lang)
    log = temp / (lang + ".log")
    env = {k: v for k, v in os.environ.items() if not k.startswith("GROOT_")}
    env.update(GOWORK="off", GROOT_FRAMEWORK=str(ROOT), TEST_GRAPH_LOG=str(log))
    subprocess.run([cli, "new", app.name, "--lang", lang], cwd=temp, env=env, check=True)

    def run(*args, fail=False, **overrides):
        result = subprocess.run([cli, *args], cwd=app, env={**env, **overrides},
                                capture_output=True, text=True, timeout=200)
        if (result.returncode != 0) != fail:
            raise AssertionError(f"{lang} {args} exit={result.returncode}\n{result.stderr[:800]}\n{result.stdout[:450]}")
        return result.stdout

    run("generate", "module", "payments", "--layout", "split")
    run("generate", "service", "payments/quote")
    run("generate", "port", "inbound", "payments/preview", "--implementation", "Quote")
    for name in ("payment-store", "refund-store"):
        run("generate", "port", "outbound", "payments/" + name)
    run("generate", "adapter", "outbound", "payments/memory", "--family", "repository",
        "--implements", "PaymentStore,RefundStore", "--default")
    run("generate", "adapter", "outbound", "payments/postgres", "--family", "repository")
    run("generate", "http", "payments/compare", "--uses", "Quote,Preview")
    run("generate", "mcp", "payments/quote")
    run("wire")
    run("config", "sync")
    run("check")
    raw = run("inspect", "--full", "--json")
    doc = json.loads(raw)
    assert len(doc["families"]) == 1
    family = doc["families"][0]
    assert family["id"] == FAMILY, family
    assert family["selectorKey"] == "payments.repository.provider"
    assert sorted(family["portIds"]) == ["port:payments/outbound/PaymentStore", "port:payments/outbound/RefundStore"]
    choices = {x["name"]: x["providerId"] for x in family["candidates"]}
    assert sorted(choices) == ["memory", "postgres"]
    quote = [p for p in doc["providers"] if "port:payments/inbound/Quote" in p["portIds"]]
    assert len(quote) == 1 and "port:payments/inbound/Preview" in quote[0]["portIds"]
    for selected in ("memory", "postgres"):
        deployment = json.loads(run("inspect", "providers", "--env", "test", "--json", **{CHOOSE: selected}))
        active = deployment["families"]
        assert len(active) == 1 and active[0]["id"] == FAMILY
        assert active[0]["providerId"] == choices[selected] and active[0]["candidate"] == selected
    run("config", "validate", "--env", "test", fail=True, **{CHOOSE: "absent"})
    assert raw == run("inspect", "--full", "--json", **{CHOOSE: "postgres"})
    if lang == "go":
        (app / "cmd/service/matrix_test.go").write_text(GO_PROBE)
    else:
        (app / "matrix.test.mjs").write_text(TS_PROBE)
    run("test", "--provider", "payments/repository=missing", fail=True)
    assert not log.exists()
    run("test", "--provider", "payments/repository=postgres")
    assert log.read_text().splitlines() == ["test postgres"]
    run("test", "--all-providers", **{CHOOSE: "ignored"})
    assert log.read_text().splitlines() == ["test postgres", "test memory", "test postgres"]
    # Pinning a repository must not pin a separate cache selector. Then
    # constrain both families in one command and inspect the packaged code.
    run("generate", "port", "outbound", "payments/rate-cache")
    run("generate", "adapter", "outbound", "payments/local", "--family", "cache",
        "--implements", "RateCache", "--default")
    run("generate", "adapter", "outbound", "payments/remote", "--family", "cache")
    run("generate", "service", "payments/store-payment", "--requires", "PaymentStore,RefundStore,RateCache")
    run("generate", "http", "payments/store-payment", "--method", "POST", "--path", "/v1/payments")
    # Supply real acquisitions for custom adapter stubs. Record the exact
    # constructors each process runs, independent of which files it ships.
    for name in ("memory", "postgres", "local", "remote"):
        if lang == "typescript":
            file = app / f"src/modules/payments/adapters/outbound/{name}.ts"
            implementation = """Effect.sync(() => {
  appendFileSync("selected-adapters", "NAME\\n")
  const values = new Map<string, string>()
  return {
    save: (key: string, value: string) => Effect.sync(() => { values.set(key, value) }),
    load: (key: string) => Effect.sync(() => values.get(key)),
  }
})
""".replace("NAME", name)
            header, sep, _ = file.read_text().partition(" = Effect.")
            assert sep, file
            file.write_text('import { appendFileSync } from "node:fs"\n' + header + " = " + implementation)
        else:
            file = app / f"internal/payments/adapters/outbound/{name}/{name}.go"
            package, rest = file.read_text().split("\n", 1)
            before, sep, body = rest.partition("func New" + name.title() + "(")
            assert sep, file
            header, body = body.split("{", 1)
            line = 'f,err:=os.OpenFile("selected-adapters",os.O_CREATE|os.O_WRONLY|os.O_APPEND,0600);if err!=nil{panic(err)}; f.WriteString("'+name+'\\n"); f.Close()'
            file.write_text(package+'\nimport "os"\n'+before+sep+header+"{\n"+line+"\n"+body)
    run("wire")
    run("config", "sync")
    dist = app / "dist"
    graph = run("inspect", "--full", "--json")
    sys.path.insert(0, str(ROOT / "tests/books"))
    sys.dont_write_bytecode = True
    from parity import host, http
    for fixed, expected in [
        ({FAMILY: "memory"}, {"memory", "local", "remote"}),
        ({FAMILY: "postgres", "family:payments/cache": "remote"}, {"postgres", "remote"}),
    ]:
        flags = [arg for name, choice in fixed.items()
                 for arg in ("--provider", name.removeprefix("family:") + "=" + choice)]
        run("build", *flags)
        assert json.loads((dist / "groot/providers.json").read_text()) == fixed
        assert json.loads((dist / "groot/ir.json").read_text()) == json.loads(graph)
        if lang == "go":
            symbols = subprocess.check_output(["go", "tool", "nm", dist / "app/service"], text=True, env=env)
            shipped = {name for name in ("memory", "postgres", "local", "remote")
                       if "/payments/adapters/outbound/" + name + "." in symbols}
            command = [dist / "app/service"]
        else:
            command = [Path(shutil.which("node")).resolve(), dist / "app/index.js"]
            shipped = {p.stem for p in (dist / "app/modules/payments/adapters/outbound").glob("*.js")}
        assert shipped == expected, (lang, shipped, expected)
        log = dist / "app/selected-adapters"
        for cache in sorted(expected & {"local", "remote"}):
            log.unlink(missing_ok=True)
            with host(command, {"GROOT_PAYMENTS__CACHE__PROVIDER": cache}) as address:
                assert http(address, "/v1/payments", {"value": "check"}) == {"result": "check"}
                acquired = sorted(log.read_text().splitlines())
                assert acquired == sorted([fixed[FAMILY], cache]), (fixed, cache, acquired)
        log.unlink()
    assert raw != graph and run("inspect", "--full", "--json") == graph
    print(lang, "generated provider families passed", flush=True)


def main():
    with TemporaryDirectory(prefix="groot family ") as tmp:
        work = Path(tmp)
        cli = work / "groot"
        subprocess.run(["go", "build", "-o", cli, "./cmd/groot"], cwd=ROOT, check=True)
        for language in sys.argv[1:] or ("go", "typescript"):
            check(cli, work, language)


if __name__ == "__main__":
    main()
