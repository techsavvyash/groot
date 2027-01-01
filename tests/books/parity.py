"""Exercise both Books projects through their detached release entrypoints."""
import argparse
from contextlib import contextmanager, ExitStack
from http.client import HTTPConnection
import json
import os
from pathlib import Path
import select
import shutil
import socket
import subprocess
import sys
from tempfile import TemporaryDirectory
from time import monotonic, sleep


PROJECTS = {"go": "books-go", "typescript": "books-ts"}
PREVIEW = "/v1/invoices/preview"
PLANS = "/v1/payment-plans"
TOOL = "preview_payment_plan"
INVALID = "invoices.invalid_line"
UNAVAILABLE = "invoices.plan_unavailable"
STORE = "invoices.plan_store_unavailable"
MESSAGES = {
    INVALID: "Invalid quantity or unit price",
    UNAVAILABLE: "Payment plan unavailable",
    STORE: "Payment plans temporarily unavailable",
}


def check_ir(ir):
    assert ir["irVersion"] == "2.0"
    assert not ir["diagnostics"], ir["diagnostics"]
    assert not ir["incomplete"], ir["incomplete"]
    assert "covers" not in ir and all("covers" not in module for module in ir["modules"])
    operations = {op["id"]: set(op["portIds"]) for op in ir["operations"]}
    preview, listing, split = ["port:invoices/inbound/" + p for p in ("Preview", "PlanLister", "PlanSplitter")]
    assert operations["operation:invoices/preview"] == {preview}, operations
    assert operations["operation:invoices/list-plans"] == {listing}, operations
    assert operations["operation:invoices/preview-plan"] == {preview, split}, operations
    providers = [p for p in ir["providers"] if {listing, split} & set(p["portIds"])]
    assert len(providers) == 1 and {listing, split} <= set(providers[0]["portIds"]), providers
    bound = {b["requirementId"]: b["targetId"] for b in ir["bindings"]}
    edges = {(r["consumerId"], r["portId"]): bound[r["id"]] for r in ir["requirements"]}
    assert edges["route:invoices/list-plans", listing] == edges["tool:invoices/preview-plan", split] == providers[0]["id"]
    assert edges["route:invoices/preview", preview] == edges["tool:invoices/preview-plan", preview]
    family, = ir["families"]
    assert family["selectorKey"] == "invoices.catalog.provider"
    assert {c["name"] for c in family["candidates"]} == {"memory", "postgres"}
    store, = ir["storage"]
    assert edges[providers[0]["id"], store["portId"]] == family["id"]
    assert {p["providerId"] for p in store["implementations"]} == {c["providerId"] for c in family["candidates"]}
    assert {w["operationId"] for w in ir["workflows"]} == set(operations)
    assert not any(s["kind"] == "write" for w in ir["workflows"] for s in w["steps"])
    assert {w["operationId"] for w in ir["workflows"] if any(
        s.get("targetId") == store["id"] and s["kind"] == "read" for s in w["steps"]
    )} == {"operation:invoices/list-plans", "operation:invoices/preview-plan"}
    tool, = ir["tools"]
    assert tool["name"]["value"] == TOOL and tool["readOnly"] is True
    assert {(r["method"], r["path"]["value"]) for r in ir["routes"]} == {("POST", PREVIEW), ("GET", PLANS)}


def check_compatibility(cli, source, env, snapshot):
    """Distinguish equivalent bounds and declaration order from contract changes."""
    command = [cli, "diff", "--json", "--fail-on", "breaking", "--base"]
    unchanged = subprocess.check_output([*command, snapshot], cwd=source, env=env, timeout=90)
    assert json.loads(unchanged) == {"breaking": False, "changes": []}, unchanged
    equivalent = json.loads(snapshot.read_text())
    records = {row["id"]: row for row in equivalent["types"]}
    listing = next(op for op in equivalent["routes"] if op["id"] == "route:invoices/list-plans")
    counts = next(field for field in records[listing["outputTypeId"]]["fields"] if field["name"] == "counts")
    # Go emits the Huma bound on the field. Effect places it on the list type.
    bounds = counts.get("constraints") or records[counts["typeId"]]["constraints"]
    assert bounds["maxLength"] == 120 and bounds.get("minLength", 0) == 0, bounds
    bounds.update(minLength=0, unique=False)
    # Registrations and sets are compared by identity. In particular, Books
    # gives the same storage guarantees in any declaration order.
    store, = equivalent["storage"]
    assert len(store["guarantees"]) > 1
    for section in ("providers", "operations", "routes", "tools", "types", "storage",
                    "telemetry", "configuration", "families"):
        equivalent[section].reverse()
        for item in equivalent[section]:
            for key in ("portIds", "errorIds", "guarantees", "implementations", "attributes",
                        "operationIds", "values", "candidates"):
                if key in item:
                    item[key].reverse()
    with TemporaryDirectory() as temporary:
        baseline = Path(temporary) / "equivalent.json"
        baseline.write_text(json.dumps(equivalent))
        result = subprocess.check_output([*command, baseline], cwd=source, env=env, timeout=90)
    assert json.loads(result) == {"breaking": False, "changes": []}, result

    # The live transports below reject a removed field from an old client.
    old = json.loads(snapshot.read_text())
    old["storage"][0]["guarantees"].append("older-guarantee")
    targets = {"route:invoices/preview", "tool:invoices/preview-plan"}
    requests = {op["inputTypeId"] for op in old["routes"] + old["tools"] if op["id"] in targets}
    for record in old["types"]:
        if record["id"] in requests:
            record["fields"].append({"name": "old_quantity", "typeId": record["fields"][0]["typeId"],
                                     "optional": True, "nullable": False})
    with TemporaryDirectory() as temporary:
        baseline = Path(temporary) / "previous.json"
        baseline.write_text(json.dumps(old))
        result = subprocess.run([*command, baseline], cwd=source, env=env, capture_output=True, timeout=90)
    assert result.returncode != 0 and result.stdout, (result.stdout, result.stderr)
    report = json.loads(result.stdout)
    flagged = {c["id"] for c in report["changes"] if c["breaking"] and c["change"] == "input.old_quantity removed"}
    assert report["breaking"] and targets <= flagged, report
    assert any(c["id"] == store["id"] and c["change"] == "changed guarantees" and c["breaking"]
               for c in report["changes"]), report


def check_errors(entries, codes):
    assert {e["code"]: (e["message"], e["status"]) for e in entries} == {
        code: (MESSAGES[code], 503 if code == STORE else 400) for code in codes
    }, entries


def fields(schema, *names):
    assert schema["type"] == "object"
    assert set(schema["required"]) == set(schema["properties"]) == set(names), schema
    for name, prop in schema["properties"].items():
        if name in ("instalments_paise", "counts"):
            assert prop["type"] == "array", prop
            prop = prop["items"]
        assert prop["type"] == "integer", prop
    return schema["properties"]


def check_contracts(spec, tools):
    def schema(body):
        obj = body["content"]["application/json"]["schema"]
        if "$ref" in obj:
            obj = spec["components"]["schemas"][obj["$ref"].split("/")[-1]]
        return obj

    post = spec["paths"][PREVIEW]["post"]
    get = spec["paths"][PLANS]["get"]
    assert post["operationId"] == "previewInvoice" and get["operationId"] == "listPaymentPlans"
    assert not get.get("parameters") and "requestBody" not in get
    rejected = ["400", "413", "415", "422"]
    for error in [schema(post["responses"][status]) for status in rejected] + [schema(get["responses"]["503"])]:
        assert set(error["required"]) == {"code", "message"}, error
        assert {"code", "message"} <= set(error["properties"]) <= {"code", "message", "fields", "details"}, error
    for status in ("400", "422"):
        issue = schema(post["responses"][status])["properties"]["fields"]["items"]
        if "$ref" in issue:
            issue = spec["components"]["schemas"][issue["$ref"].split("/")[-1]]
        assert set(issue["required"]) == set(issue["properties"]) == {"path", "message"}, issue
    check_errors(post["x-groot-errors"], [INVALID])
    check_errors(get["x-groot-errors"], [STORE])
    line = schema(post["requestBody"])
    assert line["additionalProperties"] is False
    props = fields(line, "quantity", "unit_price_paise")
    for name, limit in (("quantity", 100000), ("unit_price_paise", 10**9)):
        assert (props[name]["minimum"], props[name]["maximum"]) == (1, limit)
    fields(schema(post["responses"]["200"]), "subtotal_paise", "discount_paise", "total_paise")
    counts = fields(schema(get["responses"]["200"]), "counts")["counts"]
    assert counts.get("maxItems") == 120 and counts.get("minItems", 0) == 0
    tool, = tools
    assert tool["name"] == TOOL and tool["annotations"]["readOnlyHint"] is True
    assert tool["_meta"]["groot.dev/operationId"] == "operation:invoices/preview-plan"
    assert not tool["annotations"].get("destructiveHint")
    check_errors(tool["_meta"]["groot.dev/errors"], MESSAGES)
    assert tool["inputSchema"]["additionalProperties"] is False
    fields(tool["inputSchema"], "units", "price_paise", "payments")
    amounts = fields(tool["outputSchema"], "total_paise", "instalments_paise")["instalments_paise"]
    assert (amounts.get("minItems"), amounts.get("maxItems")) == (1, 120), amounts


@contextmanager
def host(command, env, stdio=False):
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        addr = "127.0.0.1:%d" % sock.getsockname()[1]
    flags = {"GROOT_MCP_STDIO": "1"} if stdio else {"GROOT_ADDR": addr}
    with subprocess.Popen(command, cwd=command[-1].parent, env={"PATH": "/usr/bin:/bin", **env, **flags},
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE if stdio else None) as proc:
        try:
            if stdio:
                yield proc
                return
            deadline = monotonic() + 15
            while proc.poll() is None and monotonic() < deadline:
                try:
                    with socket.create_connection(("127.0.0.1", int(addr.split(":")[1])), timeout=1):
                        break
                except OSError:
                    sleep(0.1)
            else:
                raise AssertionError(f"Books host failed to start (exit {proc.poll()})")
            yield addr
        finally:
            if proc.poll() is None:
                proc.terminate()
            try:
                proc.wait(timeout=8)
            except subprocess.TimeoutExpired:
                proc.kill()
                raise


def http(addr, path, body=None, status=200, headers=None, encoded=None):
    conn = HTTPConnection(addr, timeout=10)
    try:
        data = encoded if encoded is not None else json.dumps(body) if body is not None else None
        conn.request("GET" if data is None else "POST", path, data,
                     {"Content-Type": "application/json", **(headers or {})})
        with conn.getresponse() as response:
            if headers is None:
                assert response.status == status, (path, body, status, response.status)
            else:
                if response.getheader("Mcp-Session-Id"):
                    headers["Mcp-Session-Id"] = response.getheader("Mcp-Session-Id")
                if "id" not in body:
                    assert response.status in (200, 202, 204)
                    return
                assert response.status == 200, (body["method"], response.status)
                if response.headers.get_content_type() == "text/event-stream":
                    for line in response:
                        if line.startswith(b"data:") and line[5:].strip():
                            return json.loads(line[5:])
                    raise AssertionError("MCP response ended before the event")
            return json.load(response)
    finally:
        conn.close()


def field_issues(*paths):
    return [{"path": name, "message": "Invalid value"} for name in sorted(paths)]


def verify_raw_requests(addr):
    """Send the bytes that a normal JSON client would reserialize or discard."""
    body = b'{"quantity":12,"unit_price_paise":10000}'
    valid = {"subtotal_paise": 120000, "discount_paise": 6000, "total_paise": 114000}
    invalid = {"code": "groot.invalid_request", "message": "Invalid request"}

    def post(data, status, content_type="application/json", extra=None, field=None):
        conn = HTTPConnection(addr, timeout=10)
        try:
            headers = {"Content-Type": content_type} if content_type else {}
            conn.request("POST", PREVIEW, data, {**headers, **(extra or {})})
            with conn.getresponse() as response:
                assert response.status == status, (content_type, status, response.status)
                expected = valid if status == 200 else invalid
                if status == 413:
                    expected = {**invalid, "message": "Request body too large"}
                if field:
                    expected = {**expected, "fields": field_issues(field)}
                result = json.load(response)
                assert result == expected, (content_type, status, expected, result)
        finally:
            conn.close()

    for media in (None, "application/json; charset=utf-8", "Application/Vnd.Books+JSON"):
        post(body, 200, media)
    for literal in (b"12.0", b"1.2e1", b"1200e-2"):
        post(body.replace(b"12", literal), 200)
    for malformed in (b"", b"  ", b'{"quantity":', body + b"{}"):
        post(malformed, 400)
    post(body, 415, "text/plain")
    # The listener can reject from the headers before reading a single byte.
    post(None, 413, extra={"Content-Length": str((1 << 20) + 1), "Expect": "100-continue"})
    for wrong_shape in (b"null", b"[]", body.replace(b"12", b'12,"Quantity":3')):
        post(wrong_shape, 422)
    post(body.replace(b"quantity", b"Quantity"), 422, field="quantity")
    post(body.replace(b"unit_price_paise", b"Unit_price_paise"), 422, field="unit_price_paise")
    post(body.replace(b"12", b"12.00000000000000001"), 422, field="quantity")
    post(body.replace(b"10000", b"10000.00000000000001"), 422, field="unit_price_paise")
    post(body.replace(b"12", b'"12"'), 422, field="quantity")


class MCP:
    """One initialized client over either streamable HTTP or newline-delimited stdio."""
    def __init__(self, endpoint, headers=None):
        self.endpoint = endpoint
        self.headers = {"Accept": "application/json, text/event-stream", **(headers or {})}
        self.sequence = 0
        info = self.rpc("initialize", protocolVersion="2025-06-18", capabilities={},
                        clientInfo={"name": "books-test", "version": "1"})
        self.headers["MCP-Protocol-Version"] = info["protocolVersion"]
        self.rpc("notifications/initialized")

    def rpc(self, method, **params):
        reply = self.exchange(method, **params)
        if reply is not None:
            assert "result" in reply, (method, reply)
            return reply["result"]

    def exchange(self, method, *, unit_token=None, **params):
        message = {"jsonrpc": "2.0", "method": method, "params": params}
        if not method.startswith("notifications/"):
            self.sequence += 1
            message["id"] = self.sequence
        encoded = json.dumps(message)
        if unit_token is not None:
            assert encoded.count('"UNIT_TOKEN"') == 1
            encoded = encoded.replace('"UNIT_TOKEN"', unit_token)
        if isinstance(self.endpoint, str):
            reply = http(self.endpoint, "/mcp", message, headers=self.headers, encoded=encoded)
        else:
            proc = self.endpoint
            proc.stdin.write(encoded.encode() + b"\n")
            proc.stdin.flush()
            if "id" not in message:
                return
            if not select.select([proc.stdout], [], [], 15)[0]:
                raise AssertionError(f"stdio timeout on {method}")
            reply = json.loads(proc.stdout.readline())
        if "id" in message:
            assert reply["id"] == message["id"], (method, reply)
            return reply

    def invalid_arguments(self):
        valid = {"units": 12, "price_paise": 10000, "payments": 3}
        def invalid(*paths):
            meta = {"groot.dev/code": "groot.invalid_request"}
            if paths:
                meta["groot.dev/fields"] = field_issues(*paths)
            return {"isError": True, "_meta": meta,
                    "content": [{"type": "text", "text": "Invalid request"}]}

        cases = [({"units": 12}, ("payments", "price_paise")),
                 ({**valid, "units": 1.5}, ("units",)), ({**valid, "units": None}, ("units",)),
                 ({**valid, "units": "12"}, ("units",)),
                 ({**valid, "private_field": "do not echo"}, ()), ({**valid, "old_quantity": 12}, ())]
        for bad, paths in cases:
            result = self.rpc("tools/call", name=TOOL, arguments=bad)
            assert result == invalid(*paths), result
        for token in ("12.00000000000000001", "1e-500", "0.999999999999999999", "1e500"):
            result = self.rpc("tools/call", name=TOOL, arguments={**valid, "units": "UNIT_TOKEN"}, unit_token=token)
            assert result == invalid("units"), (token, result)
        exact = self.rpc("tools/call", name=TOOL, arguments={**valid, "units": "UNIT_TOKEN"}, unit_token="1.2e1")
        assert exact["structuredContent"] == {"total_paise": 114000, "instalments_paise": [38000] * 3}
        # A non-object arguments envelope is a JSON-RPC protocol failure.
        reply = self.exchange("tools/call", name=TOOL, arguments=[])
        assert "result" not in reply and reply["error"]["code"] == -32602, reply

    def plan(self, units, price, payments, expected):
        result = self.rpc("tools/call", name=TOOL, arguments={
            "units": units, "price_paise": price, "payments": payments})
        if isinstance(expected, str):
            assert result["isError"] is True and result["_meta"]["groot.dev/code"] == expected
            text, = result["content"]
            message = MESSAGES[expected]
            if text["text"] != message:
                assert json.loads(text["text"]) == {"code": expected, "message": message}
            assert not result.get("structuredContent")
            assert not any(term in json.dumps(result) for term in ("invoices_payment_plans", "groot_test", "SQLSTATE"))
        else:
            assert not result.get("isError"), result
            assert result["structuredContent"] == {"total_paise": sum(expected), "instalments_paise": expected}, result


def verify_memory(command, contracts, project_name):
    spec = json.loads((contracts / "openapi.json").read_text())
    tools = json.loads((contracts / "mcp.json").read_text())["tools"]
    assert spec["info"]["title"] == project_name
    with host(command, {}) as addr:
        assert http(addr, "/openapi.json") == spec
        assert http(addr, PLANS) == {"counts": [1, 3]}
        verify_raw_requests(addr)
        # Include a fractional discount and the highest permitted subtotal.
        for units, price, discount in [(1, 1, 0), (9, 10000, 0), (10, 10000, 5000),
                                       (11, 101, 55), (12, 10000, 6000), (100000, 10**9, 5 * 10**12)]:
            result = http(addr, PREVIEW, {"quantity": units, "unit_price_paise": price})
            assert result == {"subtotal_paise": units * price, "discount_paise": discount,
                              "total_paise": units * price - discount}, result
        invalid = [
            ({"quantity": q, "unit_price_paise": p}, field) for q, p, field in
            [(0, 1, "quantity"), (1, 0, "unit_price_paise"), (100001, 1, "quantity"),
             (1, 10**9 + 1, "unit_price_paise"), (1.5, 1, "quantity")]
        ]
        invalid.extend([({"quantity": 1}, "unit_price_paise"),
                        ({"quantity": 1, "unit_price_paise": 1, "unexpected": True}, None),
                        ({"quantity": 12, "unit_price_paise": 10000, "old_quantity": 12}, None)])
        for body, field in invalid:
            result = http(addr, PREVIEW, body, 422)
            expected = {"code": "groot.invalid_request", "message": "Invalid request"}
            if field:
                expected["fields"] = field_issues(field)
            assert result == expected, (body, result)
        with host(command, {}, stdio=True) as proc:
            for client in (MCP(addr), MCP(proc)):
                assert client.rpc("tools/list")["tools"] == tools
                client.invalid_arguments()
                client.plan(12.0, 10000, 3, [38000] * 3)
                client.plan(12, 10000, 3, [38000] * 3)
                client.plan(9, 101, 3, [303, 303, 303])
                client.plan(10, 101, 3, [320, 320, 320])
                client.plan(11, 101, 1, [1056])
                client.plan(100_000, 10**9, 3, [31_666_666_666_668, 31_666_666_666_666, 31_666_666_666_666])
                client.plan(1, 101, 3, [35, 33, 33])
                client.plan(1, 3, 3, [1, 1, 1])
                client.plan(1, 2, 3, UNAVAILABLE)
                client.plan(12, 10000, 2, UNAVAILABLE)
                client.plan(0, 10000, 3, INVALID)
                client.plan(1, 10**9 + 1, 1, INVALID)
    check_contracts(spec, tools)


def verify_postgres(cli, commands, projects):
    sys.dont_write_bytecode = True
    sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "storage"))
    from postgres import Postgres

    initdb = shutil.which("initdb", path=os.environ.get("GROOT_PG_BINDIR"))
    if not initdb:
        raise SystemExit("--postgres requires PostgreSQL server tools on PATH")
    with TemporaryDirectory(prefix="grpg-", dir="/tmp") as tmp, Postgres(Path(tmp), Path(initdb).parent) as db:
        # The checked-in projects own separate ledgers. Fresh scaffolds use
        # the same name to test changing language against an existing ledger.
        names = sorted({project.name for project in projects})
        admins = {name: db.create(name) for name in names}
        test_env = {k: v for k, v in os.environ.items() if not k.startswith(("GROOT_", "PG"))}
        test_env["GOWORK"] = "off"

        def migrate(project, action, *extra):
            raw = subprocess.check_output(
                [cli, "migrate", action, "--schema", "public", "--json", *extra],
                cwd=project, env={**test_env, "GROOT_MIGRATION_DSN": admins[project.name]}, timeout=45)
            return json.loads(raw)

        plans = [migrate(project, "plan") for project in projects]
        assert len({plan["id"] for plan in plans}) == len(names), plans
        migration, = plans[0]["migrations"]
        assert not migration["requiresDestructiveReview"]
        for project, plan in zip(projects, plans):
            assert plan["project"] == project.name and plan["schema"] == "public"
            assert plan["version"] == plans[0]["version"] and plan["migrations"] == [migration], plans
            result = migrate(project, "apply", "--expect", plan["id"])
            applied, = result["applied"]
            assert applied["id"] == migration["id"] and applied["sha256"] == migration["sha256"]
            assert not migrate(project, "verify")["pending"]
        db.sql("CREATE ROLE books_reader LOGIN")
        for name in names:
            assert db.sql("SELECT payments FROM invoices_payment_plans ORDER BY payments", name) == "1\n3"
            db.sql("GRANT SELECT ON invoices_payment_plans TO books_reader", name)
        # Exercise the tests shipped inside each application against the same
        # read-only role as the detached services. Never pass the migration DSN.
        readers = {name: admin.replace("groot_test@", "books_reader@") for name, admin in admins.items()}
        for project in projects:
            reader, admin = readers[project.name], admins[project.name]
            assert reader != admin
            # A real deployment credential must never silently turn an
            # explicitly selected PostgreSQL test into a green memory run.
            missing = subprocess.run(
                [cli, "test", "--provider", "invoices/catalog=postgres"],
                cwd=project, env={**test_env, "GROOT_INVOICES__POSTGRES__DSN": reader},
                capture_output=True, text=True, timeout=300,
            )
            report = missing.stdout + missing.stderr
            assert missing.returncode != 0 and "GROOT_TEST_POSTGRES" in report
            assert reader not in report and admin not in report
            subprocess.run([cli, "test", "--provider", "invoices/catalog=memory"], cwd=project,
                           env={**test_env, "GROOT_TEST_POSTGRES": "invalid-test-dsn"}, check=True, timeout=300)
            subprocess.run([cli, "test", "--all-providers"], cwd=project,
                           env={**test_env, "GROOT_TEST_POSTGRES": reader}, check=True, timeout=300)
        print("Books provider matrix: selected memory, missing test DSN and both real providers passed", flush=True)
        with ExitStack() as stack:
            hosts = [stack.enter_context(host(cmd, {
                "GROOT_INVOICES__CATALOG__PROVIDER": "postgres",
                "GROOT_INVOICES__POSTGRES__DSN": readers[project.name],
            })) for cmd, project in zip(commands, projects)]
            clients = {addr: MCP(addr) for addr in hosts}
            for addr, client in clients.items():
                assert http(addr, PLANS) == {"counts": [1, 3]}
                client.plan(12, 10000, 3, [38000] * 3)
            # Apply the change once per catalog. A replay must not reseed it.
            changed = set()
            for name in names:
                db.sql("UPDATE invoices_payment_plans SET payments = 2 WHERE payments = 3", name)
                changed.add(name)
                for addr, project in zip(hosts, projects):
                    expected = [1, 2] if project.name in changed else [1, 3]
                    assert http(addr, PLANS) == {"counts": expected}
            for project, plan in zip(projects, plans):
                assert not migrate(project, "apply", "--expect", plan["id"])["pending"]
            for addr, client in clients.items():
                assert http(addr, PLANS) == {"counts": [1, 2]}
                client.plan(1, 101, 2, [51, 50])
                client.plan(12, 10000, 3, UNAVAILABLE)
            for name in names:
                db.sql("DELETE FROM invoices_payment_plans", name)
            for addr, client in clients.items():
                assert http(addr, PLANS) == {"counts": []}
                client.plan(1, 101, 1, UNAVAILABLE)
            for name in names:
                db.sql("ALTER TABLE invoices_payment_plans RENAME TO unavailable", name)
            for addr, client in clients.items():
                assert http(addr, PLANS, status=503) == {"code": STORE, "message": MESSAGES[STORE]}
                client.plan(1, 101, 2, STORE)
                client.plan(0, 101, 2, INVALID)
                client.plan(1, 1, 2, UNAVAILABLE)
                client.plan(1, 101, 0, UNAVAILABLE)
                client.plan(1, 200, 121, UNAVAILABLE)
                assert http(addr, PREVIEW, {"quantity": 1, "unit_price_paise": 101})["total_paise"] == 101


def verify_fixed_builds(cli, source, language, env):
    """Build both ways, checking executable contents, startup and ownership."""
    dist = source / "dist"
    choice_key = "GROOT_INVOICES__CATALOG__PROVIDER"
    files = [source / name for name in ("groot.yaml", ".groot/state.json", "config/default.yaml", "config/schema.json")]
    if language == "go":
        files.extend(source.glob("internal/**/*.go"))
        files.extend(source.glob("cmd/**/*.go"))
    else:
        files.extend(source.glob("src/**/*.ts"))
    original = {path: path.read_bytes() for path in files if path.is_file()}
    previous_ir = None
    for choice, other in [("memory", "postgres"), ("postgres", "memory")]:
        subprocess.run([cli, "build", "--provider", "invoices/catalog=" + choice],
                       cwd=source, env={**env, choice_key: other}, check=True, timeout=240)
        manifest = json.loads((dist / "groot/manifest.json").read_text())
        expected = {"family:invoices/catalog": choice}
        assert manifest["providers"] == json.loads((dist / "groot/providers.json").read_text()) == expected
        ir = (dist / "groot/ir.json").read_bytes()
        check_ir(json.loads(ir))
        if previous_ir:
            assert previous_ir == ir
        previous_ir = ir
        command = [source / manifest["entrypoint"]]
        if language == "go":
            symbols = subprocess.check_output(["go", "tool", "nm", *command], text=True, env=env)
            assert f"/invoices/adapters/outbound/{choice}." in symbols
            assert f"/invoices/adapters/outbound/{other}." not in symbols
        else:
            command.insert(0, Path(shutil.which("node")).resolve())
            for root in (dist / "app", dist):
                adapters = root / "modules/invoices/adapters/outbound"
                assert (adapters / (choice + ".js")).is_file()
                assert not (adapters / (other + ".js")).exists()
        if choice == "memory":
            with host(command, {}) as addr:
                assert http(addr, PLANS) == {"counts": [1, 3]}
                MCP(addr).plan(9, 101, 3, [303, 303, 303])
        # A pin is also the default. A database-only build therefore needs
        # the DSN even without a deployment selector.
        failures = [({choice_key: other}, "invoices.catalog.provider")]
        if choice == "postgres":
            failures.append(({}, "invoices.postgres.dsn"))
        for settings, diagnostic in failures:
            result = subprocess.run(command, cwd=command[-1].parent, env={"GROOT_ADDR": "127.0.0.1:0", **settings},
                                    capture_output=True, text=True, timeout=10)
            assert result.returncode and diagnostic in result.stderr + result.stdout, diagnostic
        assert all(p.read_bytes() == data for p, data in original.items()), "build edited the source project"
    before = (dist / "groot/manifest.json").read_bytes()
    rejected = subprocess.run([cli, "build", "--provider", "invoices/catalog=unknown"], cwd=source, env=env,
                              capture_output=True, text=True, timeout=180)
    assert rejected.returncode and "unknown candidate" in rejected.stderr, rejected.stderr[:400]
    assert (dist / "groot/manifest.json").read_bytes() == before
    subprocess.run([cli, "doctor"], cwd=source, env=env, check=True, timeout=180)
    print(f"Books {language}: fixed memory and PostgreSQL builds passed", flush=True)


def build(args, work, language):
    env = {k: v for k, v in os.environ.items() if not k.startswith(("GROOT_", "PG"))}
    env["GOWORK"] = "off"
    root = work / language
    root.mkdir()
    if args.projects:
        # Copy the app, preserving checkout-relative runtime paths. No generated
        # outputs, local overrides or dependency installs touch the originals.
        name = PROJECTS[language]
        source = root / "examples" / name
        project = args.projects / name

        def ignore(directory, names):
            if Path(directory) == project:
                return {"dist", "node_modules", "service", ".env", ".git"}
            if Path(directory) == project / ".groot":
                return set(names) - {"state.json"}
            return {"local.yaml"} if Path(directory) == project / "config" else set()

        shutil.copytree(project, source, ignore=ignore)
        runtimes = args.projects.resolve().parent / "runtimes"
        if runtimes.is_dir():
            (root / "runtimes").symlink_to(runtimes, target_is_directory=True)
        if language == "typescript":
            subprocess.run(["npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund"],
                           cwd=source, env=env, check=True)
    else:
        name = "books"
        subprocess.run([args.cli, "new", name, "--template", "books", "--lang", language],
                       cwd=root, env=env, check=True)
        source = root / name
    # Either source must be a complete project with a replayable declaration.
    plan = json.loads(subprocess.check_output([args.cli, "plan", "--json"], cwd=source, env=env, timeout=240))
    assert plan["project"] == name and plan["language"] == language
    assert not plan["files"] and plan["beforeFacts"] == plan["afterFacts"], plan["files"]
    if args.fixed_providers:
        verify_fixed_builds(args.cli, source, language, env)
    subprocess.run([args.cli, "build"], cwd=source, env=env, check=True)
    dist = source / "dist"
    check_ir(json.loads((dist / "groot/ir.json").read_text()))
    check_compatibility(args.cli, source, env, dist / "groot/ir.json")
    manifest = json.loads((dist / "groot/manifest.json").read_text())
    assert "providers" not in manifest and not (dist / "groot/providers.json").exists()
    # Move the built app out of its project to prove it runs on its own.
    output = (dist / "app").rename(work / ("detached-" + language))
    command = [output / Path(manifest["entrypoint"]).relative_to("dist/app")]
    if language == "typescript":
        command.insert(0, Path(shutil.which("node")).resolve())
    verify_memory(command, dist / "contracts", name)
    print(f"Books {language}: detached HTTP, MCP over HTTP and stdio, contracts and bindings passed", flush=True)
    return command, source


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cli", type=Path, required=True)
    parser.add_argument("--language", choices=["go", "typescript", "both"], default="both")
    parser.add_argument("--projects", type=Path, help="Test copies of DIR/books-go and DIR/books-ts from a checkout")
    parser.add_argument("--fixed-providers", action="store_true", help="Check fixed builds before the configurable build")
    parser.add_argument("--postgres", action="store_true", help="Also check a disposable private PostgreSQL catalog")
    args = parser.parse_args()
    args.cli = args.cli.resolve(strict=True)
    languages = ["go", "typescript"] if args.language == "both" else [args.language]
    with TemporaryDirectory(prefix="groot-books-") as work:
        builds = [build(args, Path(work), lang) for lang in languages]
        commands, projects = zip(*builds)
        if len(commands) == 2:
            # Run the developer walkthrough against two hosts concurrently.
            # The client needs neither checkout-relative dependencies nor credentials.
            demo = Path(__file__).resolve().parents[2] / "examples/compare.mjs"
            with host(commands[0], {}) as go, host(commands[1], {}) as effect:
                subprocess.run([shutil.which("node"), demo, go.split(":")[1], effect.split(":")[1]],
                               cwd=work, check=True, timeout=30)
        if args.postgres:
            verify_postgres(args.cli, commands, projects)
            print("Books PostgreSQL: seeded catalog, live changes and redacted failures passed")


if __name__ == "__main__":
    main()
