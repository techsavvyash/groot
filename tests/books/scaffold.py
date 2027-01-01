"""Verify the reviewed Books scaffold and its native developer workflow."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
from tempfile import TemporaryDirectory


ROOT = Path(__file__).resolve().parents[2]
CUSTOM_MODULE = "example.org/checkout/books-preview"
REVIEWED_SPEC = "reviewed books.yaml"


def run(command, cwd, env):
    result = subprocess.run(command, cwd=cwd, env=env, capture_output=True, text=True, timeout=240)
    if result.returncode:
        raise AssertionError(
            f"{cwd}: {command} exited {result.returncode}\n{result.stdout[-4000:]}\n{result.stderr[-4000:]}"
        )
    return result.stdout


def digest(data):
    return hashlib.sha256(data).hexdigest()


def snapshot(root):
    """Hash authored and generated source, including the pinned runtime."""
    files = {}
    for directory, dirs, names in os.walk(root):
        directory = Path(directory)
        dirs[:] = sorted(name for name in dirs if name != "node_modules" and (name != "dist" or directory != root))
        for name in names:
            path = directory / name
            relative = path.relative_to(root).as_posix()
            if relative != "service" and path.is_file():
                files[relative] = digest(path.read_bytes())
    return files


def unchanged(before, after):
    changed = sorted(name for name in before.keys() | after.keys() if before.get(name) != after.get(name))
    assert not changed, f"unexpected changes: {changed}"


def portable_lock(root, name):
    lockfile = root / "package-lock.json"
    lock = json.loads(lockfile.read_text())
    assert lock["name"] == lock["packages"][""]["name"] == name
    runtime = lock["packages"]["node_modules/@groot/typescript-runtime"]
    storage = lock["packages"]["node_modules/@groot/typescript-storage"]
    assert runtime["link"] and runtime["resolved"] == ".groot/runtime/typescript", runtime
    assert storage["link"] and storage["resolved"] == ".groot/runtime/typescript/storage", storage
    for package in lock["packages"].values():
        resolved = package.get("resolved", "")
        if resolved.startswith("file:"):
            resolved = resolved.removeprefix("file:")
        elif "://" in resolved and not package.get("link"):
            continue
        path = Path(resolved)
        assert not path.is_absolute() and ".." not in path.parts, resolved
    return lockfile.read_bytes()


def verify_identity(root, manifest, language, name):
    assert manifest["name"] == name and manifest["language"] == language, manifest
    assert manifest["diagnostics"] == [], manifest["diagnostics"]
    # The reviewed extension adds a fourth operation without defining its workflow.
    assert "workflows" in manifest["incomplete"], manifest["incomplete"]
    operations = {operation["id"] for operation in manifest["operations"]}
    assert {
        "operation:invoices/preview", "operation:invoices/list-plans", "operation:invoices/preview-plan",
    } <= operations, operations
    api = json.loads((root / "api/openapi.json").read_text())
    assert api["info"]["title"] == name, api["info"]
    assert api["paths"]["/v1/invoices/preview"]["post"]["operationId"] == "previewInvoice"
    assert api["paths"]["/v1/payment-plans"]["get"]["operationId"] == "listPaymentPlans"
    tool, = json.loads((root / "api/mcp.json").read_text())["tools"]
    assert tool["name"] == "preview_payment_plan"
    assert tool["_meta"]["groot.dev/operationId"] == "operation:invoices/preview-plan"
    assert (root / "README.md").read_text().splitlines()[0] == f"# {name}"
    assert (root / "AGENTS.md").read_text().splitlines()[0] == f"# {name} agent guide"


def verify_repair(cli, root, env, language):
    output = root / ("cmd/service/wire_gen.go" if language == "go" else "src/bootstrap/composition.generated.ts")
    notes = root / ("internal/invoices" if language == "go" else "src/modules/invoices") / "groot.model.yaml"
    valid = notes.read_text()
    marker = "operationId: operation:invoices/preview"
    assert marker + "\n" in valid
    original = snapshot(root)
    output.unlink()
    check = subprocess.run([cli, "check", "--json"], cwd=root, env=env, capture_output=True, text=True, timeout=240)
    assert check.returncode, check.stdout
    diagnostic, = json.loads(check.stdout)
    assert diagnostic["rule"] == "GRT201" and diagnostic["file"] == output.relative_to(root).as_posix(), diagnostic
    assert "groot wire" in diagnostic["remediation"], diagnostic
    notes.write_text(valid.replace(marker, "operationId: operation:invoices/no-such-operation", 1))
    invalid = snapshot(root)
    result = subprocess.run([cli, "wire"], cwd=root, env=env, capture_output=True, text=True, timeout=240)
    assert result.returncode and "no-such-operation" in result.stderr, (result.stdout, result.stderr)
    unchanged(invalid, snapshot(root))
    notes.write_text(valid)
    run([cli, "wire"], root, env)
    unchanged(original, snapshot(root))
    print(f"Books {language}: repaired missing wiring after rejecting an invalid workflow", flush=True)


def exercise(cli, parent, language, env):
    name = "custom-books-" + language
    root = parent / name
    # Reuse one declaration for both targets, including the Go-to-Effect override.
    spec = (ROOT / "examples/books-go/groot.yaml").read_text().rstrip()
    (parent / REVIEWED_SPEC).write_text(spec + """
    - {kind: service, target: invoices/bootstrap-status}
    - {kind: http, target: invoices/bootstrap-status}
""")
    # The fixture itself is outside this unrelated Go workspace's modules.
    # Default CLI invocation should isolate the customer's native project.
    (parent / "go.work").write_text("go 1.25.0\n\nuse .\n")
    (parent / "go.mod").write_text("module example.org/unrelated\n\ngo 1.25.0\n")
    (parent / "notes.txt").write_text("customer-owned\n")
    outside = snapshot(parent)

    def groot(*args, cwd=root):
        return run([cli, *args], cwd, env)

    target = ["--lang", language, "--project", name]
    if language == "go":
        target += ["--module", CUSTOM_MODULE]
    reviewed = json.loads(groot("plan", REVIEWED_SPEC, *target, "--json", cwd=parent))
    assert reviewed["createsProject"] and reviewed["project"] == name and reviewed["language"] == language
    assert not root.exists()
    assert {entry.name for entry in parent.iterdir()} == set(outside)
    unchanged(outside, snapshot(parent))
    files = {item["path"]: item for item in reviewed["files"]}
    assert {
        ".groot/state.json", "groot.yaml", "README.md", "AGENTS.md",
        "api/openapi.json", "api/mcp.json", ".groot/runtime/manifest.json", "config/schema.json", ".env.example",
    } <= files.keys(), sorted(files)
    assert "application.yaml" not in files and not any(path.startswith((".groot-", ".groot/tmp/")) or path == ".groot.json" for path in files)
    assert str(parent) not in json.dumps(reviewed)
    print(f"Books {language}: reviewed fresh project plan", flush=True)

    try:
        applied = json.loads(groot("apply", REVIEWED_SPEC, *target, "--expect", reviewed["id"], "--json", cwd=parent))
    except AssertionError as error:
        if "plan identifier differs from --expect" not in str(error):
            raise
        repeated = json.loads(groot("plan", REVIEWED_SPEC, *target, "--json", cwd=parent))
        current = {item["path"]: item for item in repeated["files"]}
        changed = sorted(path for path in files.keys() | current.keys() if files.get(path) != current.get(path))
        facts = sorted(key for key in reviewed.keys() | repeated.keys()
                       if key not in {"id", "files"} and reviewed.get(key) != repeated.get(key))
        raise AssertionError(f"{error}\nRepeated plan changed files {changed}; changed fields {facts}") from None
    assert applied == reviewed, "apply diverged from the reviewed plan"
    published = snapshot(root)
    for path, item in files.items():
        assert item["action"] == "create" and item["afterSha256"] == published.get(path), path
    assert {entry.name for entry in parent.iterdir()} == set(outside) | {name}
    unchanged(outside, {path: digest((parent / path).read_bytes()) for path in outside})
    verify_identity(root, json.loads(groot("inspect", "--full", "--json")), language, name)
    api = json.loads((root / "api/openapi.json").read_text())
    assert api["paths"]["/v1/invoices/bootstrap-status"]["post"]["operationId"] == "invoices_bootstrap_status"

    if language == "go":
        modfile = (root / "go.mod").read_text()
        assert modfile.startswith(f"module {CUSTOM_MODULE}\n"), modfile
        replace, = (line for line in modfile.splitlines() if line.startswith("replace "))
        assert replace.endswith("=> ./.groot/runtime/go"), replace
        bootstrap = (root / "internal/bootstrap/application.go").read_text()
        assert CUSTOM_MODULE + "/internal/invoices" in bootstrap and json.dumps(name) in bootstrap
        authored = root / "internal/invoices/domain/price.go"
    else:
        reviewed_lock = portable_lock(root, name)
        with TemporaryDirectory(prefix="portable npm ", dir=parent) as relocated:
            copy = Path(relocated) / name
            shutil.copytree(root, copy, ignore=shutil.ignore_patterns("node_modules"))
            run(["npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund"], copy, env)
            assert portable_lock(copy, name) == reviewed_lock
            for package, bundle in (
                ("typescript-runtime", "typescript"),
                ("typescript-storage", "typescript/storage"),
            ):
                path = copy / "node_modules/@groot" / package
                assert path.resolve() == (copy / ".groot/runtime" / bundle).resolve(), path
        authored = root / "src/modules/invoices/domain/price.ts"

    before = snapshot(root)
    replay = json.loads(groot("plan", "--json"))
    assert not replay.get("createsProject", False) and replay["files"] == [], replay
    custom = {(step["kind"], step["target"]) for step in replay["steps"] if step["target"] == "invoices/bootstrap-status"}
    assert custom == {("service", "invoices/bootstrap-status"), ("http", "invoices/bootstrap-status")}, custom
    assert json.loads(groot("apply", "--expect", replay["id"], "--json")) == replay
    groot("wire")
    groot("config", "sync")
    groot("contracts", "export")
    groot("contracts", "check")
    unchanged(before, snapshot(root))
    print(f"Books {language}: portable dependencies and no-op regeneration verified", flush=True)
    verify_repair(cli, root, env, language)

    edited = authored.read_bytes() + b"\n// Customer-owned pricing note.\n"
    authored.write_bytes(edited)
    groot("generate", "service", "invoices/status")
    groot("generate", "http", "invoices/status")
    groot("wire")
    groot("config", "sync")
    groot("contracts", "export")
    groot("contracts", "check")
    assert json.loads(groot("check", "--json")) == []
    groot("build")
    assert json.loads(groot("doctor", "--json"))["valid"]
    assert authored.read_bytes() == edited
    model = json.loads(groot("inspect", "--full", "--json"))
    routes = {route["id"]: route["path"]["value"] for route in model["routes"]}
    assert routes["route:invoices/status"] == "/v1/invoices/status", routes
    assert routes["route:invoices/preview"] == "/v1/invoices/preview", routes
    unchanged(outside, {path: digest((parent / path).read_bytes()) for path in outside})
    print(f"Books {language}: reviewed creation, idempotent replay, and custom operation passed", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cli", type=Path, required=True)
    parser.add_argument("--language", choices=["go", "typescript", "both"], default="both")
    args = parser.parse_args()
    cli = args.cli.resolve(strict=True)
    languages = ("go", "typescript") if args.language == "both" else (args.language,)
    env = {key: value for key, value in os.environ.items() if not key.startswith("GROOT_") and key != "GOWORK"}
    with TemporaryDirectory(prefix="groot books scaffold ") as scratch:
        parent = Path(scratch)
        templates = json.loads(run([cli, "templates", "--json"], parent, env))
        books, = [template for template in templates if template["name"] == "books"]
        assert set(books["languages"]) == {"go", "typescript"}, books
        for language in languages:
            customer = parent / (language + " customer")
            customer.mkdir()
            exercise(cli, customer, language, env)


if __name__ == "__main__":
    main()
