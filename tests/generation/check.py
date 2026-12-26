"""End-to-end test of the outside-in workflow and preservation of application edits."""
import json
import os
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory

ROOT = Path(__file__).resolve().parents[2]


def snapshot(root):
    result = {}
    for directory, dirs, files in os.walk(root):
        dirs[:] = [n for n in dirs if n not in (".git", "node_modules", "dist")]
        for file in files:
            path = Path(directory) / file
            if path != root / "service":
                result[path.relative_to(root)] = path.read_bytes()
    return result


def portable(document):
    for module in document["modules"]:
        for provider in module["providers"]:
            provider.pop("source", None)
    return document


def exercise(cli, work, language):
    env = {k: v for k, v in os.environ.items() if not k.startswith("GROOT_")}
    env.update(GOWORK="off", GROOT_FRAMEWORK=str(ROOT))
    name = "generator-" + language
    app = work / name
    go = language == "go"
    subprocess.run([cli, "new", name, "--lang", language], cwd=work, env=env, check=True)

    def run(*args, fail=False):
        cmd = subprocess.run([cli, *args], cwd=app, capture_output=True, text=True, timeout=125, env=env)
        if (cmd.returncode != 0) != fail:
            raise AssertionError(f"{language} {args} exit={cmd.returncode}\n{cmd.stdout[:500]}\n{cmd.stderr[:1200]}")
        return cmd.stdout

    def graph():
        return portable(json.loads(run("inspect", "--json")))

    def refuse(*args):
        before = snapshot(app)
        run(*args, fail=True)
        assert before == snapshot(app), (language, args, "partial change on failure")

    root = app / ("internal" if go else "src/modules") / "shipping"
    ext = ".go" if go else ".ts"
    run("generate", "module", "shipping", "--layout", "compact")
    assert (root / ("module" + ext)).is_file()
    assert not (root / ("services" + ext)).exists()
    run("generate", "config", "shipping")
    run("generate", "service", "shipping/quote")
    appfile = root / "app" / ("quote" + ext)
    with appfile.open("a") as f:
        f.write("\n// Preserve this business policy across generators.\n")
    expected = appfile.read_bytes()
    run("generate", "service", "shipping/tax")
    assert expected == appfile.read_bytes()
    compact = graph()
    assert len(compact["modules"]) == 1 and len(compact["modules"][0]["providers"]) == 2
    run("refactor", "module", "shipping", "--layout", "split")
    assert (root / ("services" + ext)).exists()
    assert compact == graph()
    run("refactor", "module", "shipping", "--layout", "compact")
    assert compact == graph()
    run("refactor", "module", "shipping", "--layout", "split")
    assert compact == graph()
    run("generate", "port", "inbound", "shipping/preview")
    run("generate", "port", "outbound", "shipping/rates")
    run("generate", "adapter", "outbound", "shipping/memory", "--implements", "Rates")
    assert (root / "ports/inbound" / ("preview" + ext)).exists()
    assert (root / "ports/outbound" / ("rates" + ext)).exists()
    run("generate", "http", "shipping/quote")
    run("generate", "http", "shipping/estimate", "--uses", "Quote,Tax", "--controller", "Estimates")
    run("generate", "mcp", "shipping/compare", "--uses", "Quote", "--uses", "Tax", "--controller", "Estimates")
    run("wire")
    run("config", "sync")
    run("config", "validate")
    assert appfile.read_bytes() == expected
    assert not json.loads(run("check", "--json"))
    view = json.loads(run("inspect", "--full", "--json"))
    routes = {item["id"] for item in view["routes"]}
    tools = {item["id"] for item in view["tools"]}
    assert routes == {"route:shipping/quote", "route:shipping/estimate"}, routes
    assert tools == {"tool:shipping/compare"}, tools
    for identity in ("route:shipping/estimate", "tool:shipping/compare"):
        requested = {r["portId"] for r in view["requirements"] if r["consumerId"] == identity}
        assert requested == {"port:shipping/inbound/Quote", "port:shipping/inbound/Tax"}, (identity, requested)
    refuse("generate", "http", "shipping/unknown", "--uses", "UnknownPort")
    refuse("generate", "port", "outbound", "shipping/../../outside")
    refuse("generate", "adapter", "outbound", "shipping/invalid", "--implements", "Unknown")
    before = snapshot(app)
    run("wire")
    assert snapshot(app) == before, "unchanged graph rewrote source"
    run("test")
    run("build")


def main():
    import sys
    with TemporaryDirectory(prefix="groot-generate-") as tmp:
        work = Path(tmp)
        cli = work / "groot"
        subprocess.run(["go", "build", "-o", cli, "./cmd/groot"], cwd=ROOT, check=True)
        for language in sys.argv[1:] or ("go", "typescript"):
            exercise(cli, work, language)
            print(f"{language} outside-in generation passed", flush=True)


if __name__ == "__main__":
    main()
