"""Generate working HTTP and MCP adapters for existing typed Books ports."""
import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
from tempfile import TemporaryDirectory

sys.dont_write_bytecode = True
from parity import MCP, PLANS, PREVIEW, TOOL, host, http
from scaffold import run, snapshot, unchanged


ESTIMATE = "/v1/invoices/estimate"
AVAILABLE = "available_plans"


def estimate_contract(spec):
    def resolve(schema):
        if "$ref" in schema:
            return spec["components"]["schemas"][schema["$ref"].split("/")[-1]]
        return schema

    def body(message):
        return resolve(message["content"]["application/json"]["schema"])

    post = spec["paths"][ESTIMATE]["post"]
    assert post["operationId"] == "invoices_estimate", post
    request = body(post["requestBody"])
    assert set(request["required"]) == set(request["properties"]) == {"quantity", "unit_paise"}, request
    response = body(post["responses"]["200"])
    result = resolve(response["properties"]["result"])
    assert set(result["properties"]) == {"subtotal", "discount", "total"}, result
    for field in [*request["properties"].values(), *result["properties"].values()]:
        assert resolve(field)["type"] in ("integer", "number"), field


def verify_live(command, contracts):
    with host(command, {}) as addr:
        spec = http(addr, "/openapi.json")
        assert spec == json.loads((contracts / "openapi.json").read_text())
        estimate_contract(spec)
        # Compare the generated mapping with the hand-written endpoint, on
        # both sides of the discount threshold and with a rounded discount.
        for quantity, unit, discount in [(9, 10000, 0), (12, 10000, 6000), (11, 101, 55)]:
            estimate = http(addr, ESTIMATE, {"quantity": quantity, "unit_paise": unit})
            preview = http(addr, PREVIEW, {"quantity": quantity, "unit_price_paise": unit})
            subtotal = quantity * unit
            expected = {"subtotal": subtotal, "discount": discount, "total": subtotal - discount}
            assert estimate == {"result": expected}, estimate
            assert preview == {key + "_paise": value for key, value in expected.items()}, preview

        client = MCP(addr)
        tools = client.rpc("tools/list")["tools"]
        assert tools == json.loads((contracts / "mcp.json").read_text())["tools"]
        assert {tool["name"] for tool in tools} == {AVAILABLE, TOOL}, tools
        tool, = [item for item in tools if item["name"] == AVAILABLE]
        assert tool["_meta"]["groot.dev/operationId"] == "operation:invoices/available"
        params = tool["inputSchema"]
        assert params["type"] == "object" and not params.get("required") and not params.get("properties"), params
        assert "result" in tool["outputSchema"]["properties"]
        listing = client.rpc("tools/call", name=AVAILABLE, arguments={})
        assert not listing.get("isError") and listing["structuredContent"] == {"result": [1, 3]}, listing
        assert http(addr, PLANS) == {"counts": [1, 3]}
        client.plan(12, 10000, 3, [38000] * 3)


def exercise(cli, parent, language):
    env = {k: v for k, v in os.environ.items() if not k.startswith(("GROOT_", "PG"))}
    env["GOWORK"] = "off"
    # Run the project's own tests under a non-default identity too.
    project = parent / ("books-go" if language == "go" else "books-ts")
    run([cli, "new", project.name, "--template", "books", "--lang", language], parent, env)

    def groot(*args):
        return run([cli, *args], project, env)

    groot("generate", "http", "invoices/estimate", "--uses", "Preview", "--controller", "Invoices",
          "--method", "POST", "--path", ESTIMATE)
    groot("generate", "mcp", "invoices/available", "--uses", "PlanLister", "--name", AVAILABLE)
    # The starter customizes these three messages. Generating another failure
    # must preserve them in both native catalogs and in the packaged service.
    groot("generate", "error", "invoices/discount-limit", "--kind", "invalid", "--detail", "limit:integer")
    groot("wire")
    errors = {entry["code"]: entry for entry in json.loads(groot("inspect", "errors", "--json"))}
    assert errors["invoices.invalid_line"]["message"] == "Invalid quantity or unit price", errors
    assert errors["invoices.plan_unavailable"]["message"] == "Payment plan unavailable", errors
    assert errors["invoices.plan_store_unavailable"]["message"] == "Payment plans temporarily unavailable", errors
    assert errors["invoices.discount_limit"]["details"] == {"limit": "integer"}, errors
    assert errors["invoices.discount_limit"]["message"] == "Discount limit", errors
    groot("contracts", "export")
    groot("test")
    groot("build")

    dist = project / "dist"
    ir = json.loads((dist / "groot/ir.json").read_text())
    ports = {op["id"]: op["portIds"] for op in ir["operations"]}
    assert ports["operation:invoices/estimate"] == ["port:invoices/inbound/Preview"], ports
    assert ports["operation:invoices/available"] == ["port:invoices/inbound/PlanLister"], ports
    manifest = json.loads((dist / "groot/manifest.json").read_text())
    command = [project / manifest["entrypoint"]]
    if language == "typescript":
        command.insert(0, Path(shutil.which("node")).resolve())
    verify_live(command, dist / "contracts")
    print(f"Books {language}: generated typed HTTP controller and zero-argument MCP tool passed", flush=True)
    if language == "typescript":
        http_dir = project / "src/modules/invoices/adapters/inbound/http"
        controller = http_dir / "invoices.controller.ts"
        original = snapshot(project)
        controller.unlink()
        groot("wire")
        unchanged(original, snapshot(project))

        # Removing a registration retires only its generated re-export. An
        # edit to the controller must prevent publication of the whole set.
        declarations = http_dir / "registrations.ts"
        content = declarations.read_text()
        entries = json.loads(content[content.index("["):content.rindex("]") + 1])
        retained = [entry for entry in entries if entry["name"] != "estimate"]
        assert len(retained) == len(entries) - 1
        disabled = "export const Registrations = " + json.dumps(retained) + " as const\n"
        declarations.write_text(disabled)
        groot("wire")
        groot("contracts", "export")
        assert ESTIMATE not in json.loads((project / "api/openapi.json").read_text())["paths"]
        assert (http_dir / "estimate.ts").is_file()
        declarations.write_text(content)
        groot("wire")
        groot("contracts", "export")
        unchanged(original, snapshot(project))

        declarations.write_text(disabled)
        (http_dir / "estimate.ts").unlink()
        owned = controller.read_bytes()
        assert b"estimate" in owned
        controller.write_bytes(owned + b"// Hand-written addition.\n")
        protected = snapshot(project)
        failed = subprocess.run([cli, "wire"], cwd=project, env=env, text=True, capture_output=True, timeout=240)
        assert failed.returncode and controller.name in failed.stderr, failed.stderr
        unchanged(protected, snapshot(project))
        controller.write_bytes(owned)
        groot("wire")
        assert "estimate" not in controller.read_text() and "preview" in controller.read_text()
        groot("contracts", "export")
        assert ESTIMATE not in json.loads((project / "api/openapi.json").read_text())["paths"]
        assert json.loads(groot("check", "--json")) == []
        print("Books typescript: protected controller repair and registration removal passed", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cli", type=Path, required=True)
    parser.add_argument("--language", choices=("go", "typescript", "both"), default="both")
    args = parser.parse_args()
    cli = args.cli.resolve(strict=True)
    languages = ("go", "typescript") if args.language == "both" else (args.language,)
    for language in languages:
        with TemporaryDirectory(prefix="groot-books-extensions-") as work:
            exercise(cli, Path(work), language)


if __name__ == "__main__":
    main()
