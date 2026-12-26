"""A no-op plan must still match current architecture, including the handler binding."""
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from jsonschema import Draft202012Validator

sys.dont_write_bytecode = True
from check import ROOT, inventory


def spec(ports="Quote", controller="Estimates"):
    return {
        "version": 1,
        "modules": [{"name": "shipping", "services": [
            {"name": "quote", "transports": ["http"]},
            {"name": "estimate", "transports": ["mcp"]},
        ]}],
        "generate": [{"kind": "mcp", "target": "shipping/compare",
                      "args": ["--uses", ports, "--controller", controller]}],
    }


def exercise(cli, work, language):
    app = work / ("intent-" + language)
    env = {k: v for k, v in os.environ.items() if not k.startswith("GROOT_")}
    env.update(GROOT_FRAMEWORK=str(ROOT), GOWORK="off")
    subprocess.run([cli, "new", app.name, "--lang", language], cwd=work, env=env, check=True)

    def run(*args, fail=False):
        result = subprocess.run([cli, *args, "--json"], cwd=app, env=env,
                                capture_output=True, text=True, timeout=240)
        if fail != (result.returncode != 0):
            raise AssertionError(f"{language} {args} exit={result.returncode}: {result.stderr[:500]} {result.stdout[:500]}")
        if fail:
            assert result.stderr.strip() or result.stdout.strip(), "missing drift diagnostic"
            return
        return json.loads(result.stdout)

    intent = app / "application.yaml"
    intent.write_text(json.dumps(spec()))
    plan = run("plan", intent.name)
    assert plan["files"], "empty project requires changes"
    run("apply", intent.name, "--expect", plan["id"])
    view = run("inspect", "--full")
    op = next(op for op in view["operations"] if op["id"] == "operation:shipping/compare")
    assert op["portIds"] == ["port:shipping/inbound/Quote"], op
    stable = inventory(app)
    assert not run("plan", intent.name)["files"]
    assert stable == inventory(app)
    for drift in (spec("Estimate"), spec("Quote,Estimate"), spec(controller="Offers")):
        intent.write_text(json.dumps(drift))
        before = inventory(app)
        run("plan", fail=True)
        run("apply", fail=True)
        assert before == inventory(app), "conflicting intent overwrote code"
    intent.write_text(json.dumps(spec()))
    assert run("inspect", "--full") == view
    assert not run("apply")["files"]
    if language == "typescript":
        storage = spec()
        storage["generate"] += [
            {"kind": "port", "target": "shipping/store", "args": ["outbound"]},
            {"kind": "port", "target": "shipping/refund-store", "args": ["outbound"]},
            {"kind": "port", "target": "shipping/cache", "args": ["outbound"]},
            {"kind": "adapter", "target": "shipping/memory", "args": ["outbound", "--implements", "Store,RefundStore", "--family", "repository", "--default"]},
            {"kind": "adapter", "target": "shipping/postgres", "args": ["outbound", "--family", "repository", "--driver", "postgres"]},
            {"kind": "adapter", "target": "shipping/pg-cache", "args": ["outbound", "--implements", "Cache", "--bind", "--driver", "postgres"]},
        ]
        intent.write_text(json.dumps(storage))
        dependency = app / "node_modules/@groot/typescript-storage"
        assert not dependency.exists()
        candidate = run("plan")
        assert candidate["files"] and not dependency.exists()
        run("apply", "--expect", candidate["id"])
        assert not dependency.exists()
        native = app / "src/modules/shipping/adapters/outbound/pg-cache.ts"
        text = native.read_text()
        text = text.replace('import type * as Context', 'import type * as NativeContext')
        text = text.replace('import type { Cache }', 'import type { Cache as CachePort }')
        text = text.replace('Context.Service.Shape<typeof Cache>', 'NativeContext.Service.Shape<\n  typeof CachePort\n>')
        native.write_text(text)
        stable = inventory(app)
        assert not run("apply")["files"]
        assert stable == inventory(app)
        direct = storage["generate"][-1]
        original = direct["args"]
        for drift in (["outbound", "--implements", "Cache", "--bind"],
                      ["outbound", "--implements", "Store", "--bind", "--driver", "postgres"]):
            direct["args"] = drift
            intent.write_text(json.dumps(storage))
            before = inventory(app)
            run("plan", fail=True)
            assert before == inventory(app)
        direct["args"] = original
    print(language, "generation intent and drift passed", flush=True)


def main():
    schema = Draft202012Validator(json.loads((ROOT / "spec/application/v1/application.schema.json").read_text()))
    for data in (spec(), spec("Quote,Estimate"), spec("port:shipping/inbound/Quote")):
        schema.validate(data)
    with TemporaryDirectory(prefix="groot intent ") as tmp:
        work = Path(tmp)
        cli = work / "groot"
        subprocess.run(["go", "build", "-o", cli, "./cmd/groot"], cwd=ROOT, check=True)
        for language in sys.argv[1:] or ("go", "typescript"):
            exercise(cli, work, language)


if __name__ == "__main__":
    main()
