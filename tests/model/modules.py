"""Resolve equal port names from two independent, explicitly imported modules."""
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

ROOT = Path(__file__).resolve().parents[2]
SUPPLIERS = ("pricing", "insurance")
GO_SERVICE = '''package app

import (
    "context"
    price "example.com/parcels/internal/pricing/ports/inbound"
    cover "example.com/parcels/internal/insurance/ports/inbound"
)

type Estimate struct {
    price price.Quote
    cover cover.Quote
}

func NewEstimate(a price.Quote, b cover.Quote) *Estimate { return &Estimate{a, b} }

func (service *Estimate) Execute(ctx context.Context, value string) (string, error) {
    first, err := service.price.Execute(ctx, value)
    if err != nil { return "", err }
    return service.cover.Execute(ctx, first)
}
'''
TS_SERVICE = '''import * as Effect from "effect/Effect"
import { Quote as Price } from "../../pricing/ports/inbound/quote.js"
import { Quote as Cover } from "../../insurance/ports/inbound/quote.js"

export const EstimateService = Effect.gen(function*() {
  const price = yield* Price
  const cover = yield* Cover
  return { execute: (value: string) => Effect.flatMap(price.execute(value), next => cover.execute(next)) }
})
'''


def exercise(cli, work, language):
    parent = work / language
    parent.mkdir()
    env = {k: v for k, v in os.environ.items() if not k.startswith("GROOT_")}
    env.update(GOWORK="off", GROOT_FRAMEWORK=str(ROOT))
    subprocess.run([cli, "new", "parcels", "--lang", language], cwd=parent, env=env, check=True)
    app = parent / "parcels"
    go = language == "go"
    root = app / ("internal" if go else "src/modules")

    def run(*args, fail=False):
        result = subprocess.run([cli, *args], cwd=app, env=env, capture_output=True, text=True, timeout=240)
        if (result.returncode != 0) != fail:
            raise AssertionError((language, args, result.returncode, result.stderr[:900], result.stdout[:500]))
        return result.stdout

    for supplier in SUPPLIERS:
        run("generate", "service", supplier + "/quote")
    run("generate", "service", "shipping/estimate")
    run("generate", "http", "shipping/estimate")
    extension = ".go" if go else ".ts"
    edited = {}
    for module in (*SUPPLIERS, "shipping"):
        file = root / module / ("module" + extension)
        data = file.read_text()
        if go:
            if module in SUPPLIERS:
                data = data.replace("package feature", 'package feature\nimport api "example.com/parcels/internal/' +
                                    module + '/ports/inbound"', 1)
                declaration = "Exports: []groot.PortRef{groot.Port[api.Quote]()}, "
            else:
                declaration = 'Imports: []string{"pricing", "insurance"}, '
            data = data.replace("groot.Module{", "groot.Module{" + declaration, 1)
        else:
            if module in SUPPLIERS:
                declaration = "exports: [PublicQuote], "
                data = 'import { Quote as PublicQuote } from "./ports/inbound/quote.js"\n' + data
            else:
                declaration = 'imports: ["pricing", "insurance"], '
            data = data.replace("Groot.module({", "Groot.module({" + declaration, 1)
        assert declaration in data
        file.write_text(data)
        edited[file] = data
    service = root / "shipping" / "app" / ("estimate" + extension)
    service.write_text(GO_SERVICE if go else TS_SERVICE)
    run("wire")
    run("check", "--json")
    doc = json.loads(run("inspect", "--full", "--json"))
    dependencies = [item for item in doc["requirements"]
                    if item["consumerId"].startswith("provider:shipping/")]
    assert len(dependencies) == 2 and len({r["id"] for r in dependencies}) == 2, dependencies
    bindings = {edge["requirementId"]: edge["targetId"] for edge in doc["bindings"]}
    assert {r["portId"] for r in dependencies} == {f"port:{owner}/inbound/Quote" for owner in SUPPLIERS}
    for edge in dependencies:
        owner = edge["portId"].split("/")[0].split(":")[1]
        assert bindings[edge["id"]].startswith(f"provider:{owner}/"), bindings
        impact = run("impact", edge["portId"], "--json")
        assert edge["consumerId"] in impact, impact
    run("build")
    assert all(path.read_text() == expected for path, expected in edited.items())
    print(language, "resolved two same-named ports by their declaring modules", flush=True)


if __name__ == "__main__":
    with TemporaryDirectory(prefix="groot module graph ") as directory:
        work = Path(directory)
        cli = work / "groot"
        subprocess.run(["go", "build", "-o", cli, "./cmd/groot"], cwd=ROOT, check=True)
        for target in sys.argv[1:] or ("go", "typescript"):
            exercise(cli, work, target)
