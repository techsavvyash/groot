"""Protect fresh Go and Effect Books scaffolds with the official Heimdall test SDKs."""
import argparse
from contextlib import contextmanager
from http.client import HTTPConnection
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
from tempfile import TemporaryDirectory
from time import monotonic, sleep

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
sys.path.insert(0, str(HERE.parent / "books"))
sys.dont_write_bytecode = True
from parity import host, MCP, PLANS, PREVIEW, STORE, TOOL

PERMISSIONS = json.loads((HERE / "permissions.json").read_text())
SDK = json.loads((ROOT / "package.json").read_text())["devDependencies"]["@techsavvyash/heimdall-sdk"]
ARGUMENTS = {"units": 12, "price_paise": 10000, "payments": 3}
PUBLIC_OPERATIONS = ("list-plans", "preview", "preview-plan")
BOOKS_ORIGIN = "https://books.example.test"
MCP_RESOURCE_PATH = "/.well-known/oauth-protected-resource/mcp"
TRANSPORT_OPTIONS = {
    "sessionCookie": {"name": "__Host-books", "origins": [BOOKS_ORIGIN]},
    "workspaceFromRequest": True,
    "mcpResource": {
        "resource": BOOKS_ORIGIN + "/mcp",
        "authorizationServers": ["https://auth.example.test"],
        "scopesSupported": ["books.read", "books.split"],
    },
}


def request(addr, path, expected, bearer=None, body=None, headers=(), *, challenge="Bearer"):
    """Preserve duplicate field lines in tests for ambiguous caller credentials."""
    conn = HTTPConnection(addr, timeout=10)
    try:
        data = None if body is None else json.dumps(body).encode()
        conn.putrequest("GET" if data is None else "POST", path)
        if data:
            conn.putheader("Content-Type", "application/json")
            conn.putheader("Content-Length", str(len(data)))
        if bearer:
            conn.putheader("Authorization", "Bearer " + bearer)
        for name, value in headers:
            conn.putheader(name, value)
        conn.endheaders(data)
        with conn.getresponse() as response:
            payload = response.read()
            assert response.status == expected, (path, expected, response.status, payload[:250])
            if expected == 401 or expected == 403 and challenge != "Bearer":
                assert response.getheader("WWW-Authenticate") == challenge, response.getheaders()
            if expected >= 400:
                for private in (b"person-", b"north", b"other-session", b"private-value", b"identity.example",
                                b"stale-session", b"opaque.test."):
                    assert private not in payload, payload[:250]
            if expected == 404:
                # An unmounted documentation route can have a plain-text response.
                assert b"previewInvoice" not in payload and b"GrootBearer" not in payload
                return None
            return json.loads(payload)
    finally:
        conn.close()


@contextmanager
def scoped_host(command, language, env, stdio=False):
    """Each Effect host shares one client until its last request has finished."""
    if language != "typescript":
        with host(command, env, stdio=stdio) as endpoint:
            yield endpoint
        return
    with TemporaryDirectory(prefix="groot-scope-") as tmp:
        log = Path(tmp) / "client.log"
        with host(command, {**env, "BOOKS_TEST_SCOPE_LOG": str(log)}, stdio=stdio) as endpoint:
            yield endpoint
            assert log.read_text().splitlines() == ["open"], "expected one live Heimdall client"
        assert log.read_text().splitlines() == ["open", "close"], "Heimdall client outlived its host"


def verify_failed_startup(command):
    """A failed client must release its resources without exposing the SDK error."""
    with TemporaryDirectory(prefix="groot-setup-") as tmp:
        log = Path(tmp) / "client.log"
        env = {"PATH": "/usr/bin:/bin", "GROOT_ADDR": "127.0.0.1:0",
               "BOOKS_TEST_FAILURE": "setup", "BOOKS_TEST_SCOPE_LOG": str(log)}
        result = subprocess.run(command, cwd=command[-1].parent, env=env,
                                capture_output=True, timeout=15)
        output = result.stdout + result.stderr
        assert result.returncode != 0 and b"Heimdall access initialization failed" in output
        assert b"private-value" not in output and b"Listening on" not in output
        assert log.read_text().splitlines() == ["open", "close"]


def verify_host(command, tools, language):
    if language == "typescript":
        verify_failed_startup(command)
    with scoped_host(command, language, {}) as addr:
        request(addr, "/openapi.json", 404, "owner")
        assert request(addr, PLANS, 401)["code"] == "groot.unauthenticated"
        assert request(addr, PLANS, 401, "private-value")["code"] == "groot.unauthenticated"
        assert request(addr, PLANS, 403, "mcp-owner")["code"] == "groot.forbidden"
        request(addr, PLANS, 401, "owner", headers=[("Authorization", "Bearer owner")])
        for values in [["south"], [""], ["north", "north"], ["north,south"]]:
            request(addr, PLANS, 403, "owner", headers=[("X-Groot-Workspace", value) for value in values])
        assert request(addr, PREVIEW, 200, "reader", {"quantity": 1, "unit_price_paise": 101})["total_paise"] == 101
        assert request(addr, PLANS, 403, "reader")["code"] == "groot.forbidden"
        assert request(addr, PLANS, 200, "reviewer", headers=[("X-Groot-Workspace", "north")]) == {"counts": [1, 3]}
        request(addr, "/mcp", 401, body={"jsonrpc": "2.0", "method": "tools/list", "id": 1})
        request(addr, "/mcp", 403, "owner", {"jsonrpc": "2.0", "method": "tools/list", "id": 1},
                [("X-Groot-Client", "web")])
        reviewer = MCP(addr, {"Authorization": "Bearer mcp-reviewer"})
        # The reviewer can preview invoices and plans, but cannot split a plan.
        assert reviewer.rpc("tools/list")["tools"] == []
        denied = reviewer.rpc("tools/call", name=TOOL, arguments=ARGUMENTS)
        assert denied["isError"] and denied["_meta"]["groot.dev/code"] == "groot.forbidden", denied
        owner = MCP(addr, {"Authorization": "Bearer mcp-owner"})
        if language == "typescript":
            assert "Mcp-Session-Id" in owner.headers, "expected stateful Effect session"
            for other in ["mcp-reviewer", "other-session"]:
                # Same user, different verified session must also re-initialize.
                request(addr, "/mcp", 404, other, {"jsonrpc": "2.0", "id": 2, "method": "tools/list"},
                        [(key, value) for key, value in owner.headers.items() if key != "Authorization"])
        assert owner.rpc("tools/list")["tools"] == tools
        owner.plan(12, 10000, 3, [38000] * 3)
    with host(command, {"BOOKS_TEST_REVOKE": "1"}) as addr:
        client = MCP(addr, {"Authorization": "Bearer mcp-owner"})
        assert client.rpc("tools/list")["tools"] == tools
        denied = client.rpc("tools/call", name=TOOL, arguments=ARGUMENTS)
        assert denied["isError"] and denied["_meta"]["groot.dev/code"] == "groot.forbidden", denied
        assert client.rpc("tools/list")["tools"] == []
    with host(command, {"BOOKS_TEST_FAILURE": "audit"}) as addr:
        assert request(addr, PLANS, 503, "owner")["code"] == "groot.access_unavailable"
    with host(command, {"BOOKS_TEST_FAILURE": "authorization"}) as addr:
        assert request(addr, PLANS, 503, "owner")["code"] == "groot.access_unavailable"
        client = MCP(addr, {"Authorization": "Bearer mcp-owner"})
        assert client.exchange("tools/list")["error"]["code"] == -32603
        failed = client.rpc("tools/call", name=TOOL, arguments=ARGUMENTS)
        assert failed["isError"] and failed["_meta"]["groot.dev/code"] == "groot.access_unavailable", failed
    with host(command, {}, stdio=True) as proc:
        client = MCP(proc)
        assert client.exchange("tools/list")["error"]["code"] == -32600
        denied = client.rpc("tools/call", name=TOOL, arguments=ARGUMENTS)
        assert denied["isError"] and denied["_meta"]["groot.dev/code"] == "groot.unauthenticated", denied
    with host(command, {"BOOKS_TEST_STDIO": "owner"}, stdio=True) as proc:
        client = MCP(proc)
        assert client.rpc("tools/list")["tools"] == []
        denied = client.rpc("tools/call", name=TOOL, arguments=ARGUMENTS)
        assert denied["isError"] and denied["_meta"]["groot.dev/code"] == "groot.forbidden", denied
    with scoped_host(command, language, {"BOOKS_TEST_STDIO": "mcp-owner"}, stdio=True) as proc:
        client = MCP(proc)
        assert client.rpc("tools/list")["tools"] == tools
        client.plan(12, 10000, 3, [38000] * 3)


@contextmanager
def introspection_server():
    """Use the real verifiers over TLS with a private, per-test trust store."""
    with TemporaryDirectory(prefix="groot-introspection-") as folder:
        root = Path(folder)
        binary = root / "issuer"
        subprocess.run(["go", "build", "-o", binary, HERE / "testdata/introspect.go"],
                       cwd=root, check=True, timeout=120, env={**os.environ, "GOWORK": "off"})
        with subprocess.Popen([binary], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True, cwd=root) as issuer:
            try:
                endpoint = issuer.stdout.readline().strip()
                assert endpoint.startswith("https://127.0.0.1:") and endpoint.endswith("/introspect"), endpoint
                certificate = str(root / "issuer.pem")
                yield {"BOOKS_TEST_INTROSPECT": endpoint, "BOOKS_TEST_CERT": certificate,
                       "NODE_EXTRA_CA_CERTS": certificate, "GODEBUG": "x509usefallbackroots=1"}, root / "revoked"
            finally:
                issuer.stdin.close()
                try:
                    issuer.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    issuer.kill()
                    raise


def verify_browser_host(addr, invoice):
    """Use raw HTTP for both preflights and errors created before the adapter runs."""
    def call(method, path, body=None, **headers):
        conn = HTTPConnection(addr, timeout=10)
        try:
            conn.request(method, path, body=body, headers={"Origin": BOOKS_ORIGIN, **headers})
            with conn.getresponse() as res:
                return res.status, res.headers, res.read()
        finally:
            conn.close()

    def values(headers, key):
        return {part.strip().lower() for line in headers.get_all(key, ()) for part in line.split(",")}

    def check_cors(headers, *, preflight=False):
        assert headers.get_all("Access-Control-Allow-Origin") == [BOOKS_ORIGIN], headers
        assert headers.get_all("Access-Control-Allow-Credentials") == ["true"], headers
        vary = values(headers, "Vary")
        assert "origin" in vary, headers
        if preflight:
            assert {"access-control-request-method", "access-control-request-headers"} <= vary, headers
            assert "post" in values(headers, "Access-Control-Allow-Methods"), headers
            assert {"content-type", "authorization", "x-groot-workspace"} <= values(headers, "Access-Control-Allow-Headers"), headers
            assert headers["Access-Control-Max-Age"] == "600", headers
        else:
            assert "accept-encoding" in vary, headers
            assert headers["X-Books-Host"] == "active", headers
            assert {"www-authenticate", "x-books-host"} <= values(headers, "Access-Control-Expose-Headers"), headers

    preflight = {"Access-Control-Request-Method": "POST",
                 "Access-Control-Request-Headers": "Content-Type, authorization, X-Groot-Workspace"}
    status, headers, data = call("OPTIONS", PREVIEW, **preflight)
    assert status == 204 and not data, (status, data[:160])
    check_cors(headers, preflight=True)
    for invalid in ({"Origin": "https://untrusted.example.test"},
                    {"Access-Control-Request-Method": "DELETE"},
                    {"Access-Control-Request-Headers": "X-Unlisted"}):
        status, headers, _ = call("OPTIONS", PREVIEW, **{**preflight, **invalid})
        assert status == 403 and "Access-Control-Allow-Origin" not in headers, (status, headers)
    for path in ("/mcp", "/healthz", "/readyz"):
        _, headers, _ = call("OPTIONS", path, **preflight)
        assert "Access-Control-Allow-Origin" not in headers, (path, headers)
    # Metadata keeps its own public, credential-free discovery policy.
    status, headers, _ = call("OPTIONS", MCP_RESOURCE_PATH, **preflight)
    assert status == 204 and headers.get_all("Access-Control-Allow-Origin") == ["*"], headers
    assert "Access-Control-Allow-Credentials" not in headers
    assert values(headers, "Access-Control-Allow-Methods") == {"get", "options"}

    status, headers, data = call("GET", PLANS)
    assert status == 401 and headers["WWW-Authenticate"] == "Bearer", (status, headers)
    assert json.loads(data)["code"] == "groot.unauthenticated"
    check_cors(headers)
    status, headers, data = call("GET", PLANS, Cookie="__Host-books=owner", **{"Sec-Fetch-Site": "same-site"})
    assert status == 200 and json.loads(data)["counts"] == [1, 3]
    check_cors(headers)

    # A valid padded body crosses both the ordinary JSON budget and Huma's
    # default 1 MiB cutoff. Query parameters must not change route selection.
    payload = json.dumps(invoice).encode()
    content = {"Content-Type": "application/json"}
    status, headers, data = call("POST", PREVIEW + "?source=web", payload.ljust(2 << 20), **content)
    assert status == 200 and json.loads(data)["total_paise"] == 101, (status, data[:128])
    check_cors(headers)
    for method, path, size in (("POST", PREVIEW, (2 << 20) + 1), ("GET", PLANS, 8193)):
        # An early 413 can close the socket while a client is still writing.
        # Let the server inspect the advertised size before transmitting bytes.
        status, headers, _ = call(method, path, **content, **{"Content-Length": str(size),
                                      "Expect": "100-continue", "Connection": "close"})
        assert status == 413, (method, path, status)
        check_cors(headers)

    # Hold the only admission slot with an unfinished body. Wait for the
    # host's 100 Continue handshake instead of sleeping for an assumed delay.
    pending = HTTPConnection(addr, timeout=10)
    try:
        pending.putrequest("POST", PREVIEW)
        pending.putheader("Content-Type", "application/json")
        pending.putheader("Content-Length", str(len(payload)))
        pending.putheader("Expect", "100-continue")
        pending.endheaders()
        interim = b""
        while not interim.endswith(b"\r\n\r\n"):
            chunk = pending.sock.recv(1024)
            assert chunk and len(interim) < 16384
            interim += chunk
        assert interim.startswith(b"HTTP/1.1 100 "), interim[:120]
        pending.send(payload[:1])
        deadline = monotonic() + 3
        while True:
            status, headers, data = call("GET", PLANS)
            if status == 429:
                break
            assert status == 401 and monotonic() < deadline, (status, data[:128])
            sleep(0.02)
        assert json.loads(data)["code"] == "groot.busy"
        check_cors(headers)
        status, headers, _ = call("OPTIONS", PREVIEW, **preflight)
        assert status == 204
        check_cors(headers, preflight=True)
        pending.send(payload[1:])
        with pending.getresponse() as response:
            assert response.status == 200 and json.loads(response.read())["total_paise"] == 101
    finally:
        pending.close()


def verify_transport_host(command, tools, language):
    resource = TRANSPORT_OPTIONS["mcpResource"]
    challenge = f'Bearer resource_metadata="{BOOKS_ORIGIN}{MCP_RESOURCE_PATH}"'
    origin = ("Origin", BOOKS_ORIGIN)
    owner_cookie = ("Cookie", "__Host-books=owner")
    reader_cookie = ("Cookie", "__Host-books=reader")
    stale_cookie = ("Cookie", "__Host-books=stale-session")
    invoice = {"quantity": 1, "unit_price_paise": 101}
    list_tools = {"jsonrpc": "2.0", "method": "tools/list", "id": 1}
    with introspection_server() as (issuer, revoked), scoped_host(command, language, issuer) as addr:
        verify_browser_host(addr, invoice)
        assert request(addr, PREVIEW, 200, body=invoice)["total_paise"] == 101
        assert request(addr, PREVIEW, 200, body=invoice, headers=[stale_cookie, origin])["total_paise"] == 101
        assert request(addr, PREVIEW, 403, body=invoice, headers=[owner_cookie])["code"] == "groot.forbidden"
        request(addr, PREVIEW, 403, body=invoice, headers=[owner_cookie, ("Origin", "https://untrusted.example.test")])
        request(addr, PREVIEW, 403, body=invoice, headers=[owner_cookie, origin, ("Sec-Fetch-Site", "cross-site")])

        # The public root still calls a plan-lister that requires permission.
        assert request(addr, PLANS, 401)["code"] == "groot.unauthenticated"
        assert request(addr, PLANS, 200, headers=[owner_cookie]) == {"counts": [1, 3]}
        assert request(addr, PLANS, 200, "owner") == {"counts": [1, 3]}
        assert request(addr, PLANS, 401, headers=[stale_cookie])["code"] == "groot.unauthenticated"
        request(addr, PLANS, 401, "owner", headers=[owner_cookie])
        request(addr, PLANS, 401, headers=[owner_cookie, owner_cookie])
        request(addr, PLANS, 401, headers=[("Cookie", "__Host-books=owner; __Host-books=reader")])
        assert request(addr, PLANS, 403, headers=[reader_cookie, ("X-Groot-Workspace", "north")])["code"] == "groot.forbidden"
        assert request(addr, PLANS, 200, headers=[reader_cookie, ("X-Groot-Workspace", "south")]) == {"counts": [1, 3]}
        request(addr, PLANS, 403, headers=[owner_cookie, ("X-Groot-Workspace", "south")])
        request(addr, PLANS, 403, headers=[reader_cookie, ("X-Groot-Workspace", "north"), ("X-Groot-Workspace", "south")])

        metadata = request(addr, MCP_RESOURCE_PATH, 200, headers=[("X-Forwarded-Host", "untrusted.example.test")])
        assert metadata == {
            "resource": resource["resource"],
            "authorization_servers": resource["authorizationServers"],
            "scopes_supported": resource["scopesSupported"],
            "bearer_methods_supported": ["header"],
        }, metadata
        for invalid_token in (None, "opaque.test.invalid", "opaque.test.wrong-account", "mcp-owner",
                              "opaque.test.wrong-audience", "opaque.test.wrong-client", "opaque.test.expired",
                              "opaque.test.unlinked"):
            denied = request(addr, "/mcp", 401, invalid_token, list_tools, challenge=challenge)
            assert denied["code"] == "groot.unauthenticated"
        assert request(addr, "/mcp", 503, "opaque.test.outage", list_tools)["code"] == "groot.access_unavailable"
        request(addr, "/mcp", 401, body=list_tools, headers=[owner_cookie], challenge=challenge)
        token_cookie = ("Cookie", "__Host-books=opaque.test.owner")
        request(addr, "/mcp", 401, body=list_tools, headers=[token_cookie], challenge=challenge)
        request(addr, "/mcp", 403, "opaque.test.owner", list_tools, [("Origin", "https://untrusted.example.test")])
        request(addr, PLANS, 401, "opaque.test.owner")
        request(addr, "/mcp", 403, "opaque.test.owner", list_tools, [("X-Groot-Workspace", "south")])
        # The reviewer lacks workspace authority, the owner has an insufficient
        # OAuth grant. Neither may discover or invoke a tool that needs plan.split.
        call = {"jsonrpc": "2.0", "method": "tools/call", "params": {"name": TOOL, "arguments": ARGUMENTS}, "id": 3}
        for label in ("reviewer", "limited"):
            caller = MCP(addr, {"Authorization": "Bearer opaque.test." + label})
            assert caller.rpc("tools/list")["tools"] == []
            required = challenge.replace("Bearer ", 'Bearer error="insufficient_scope", ') if label == "limited" else "Bearer"
            denied = request(addr, "/mcp", 403, body=call, headers=list(caller.headers.items()), challenge=required)
            assert denied["code"] == "groot.forbidden", denied
        owner = MCP(addr, {"Authorization": "Bearer opaque.test.owner"})
        assert owner.rpc("tools/list")["tools"] == tools
        owner.plan(12, 10000, 3, [38000] * 3)
        # Revoking the external grant must take effect on a previously
        # authenticated MCP connection even with an active Heimdall session.
        revoked.touch()
        denied = request(addr, "/mcp", 401, body=call, headers=list(owner.headers.items()), challenge=challenge)
        assert denied["code"] == "groot.unauthenticated", denied


def verify_postgres(cli, project, command, test_env):
    """Check access before storage and distinguish dependency failures."""
    sys.path.insert(0, str(HERE.parent / "storage"))
    from postgres import Postgres

    initdb = shutil.which("initdb", path=os.environ.get("GROOT_PG_BINDIR"))
    if not initdb:
        raise SystemExit("--postgres requires the PostgreSQL server tools")
    with TemporaryDirectory(prefix="grpg-", dir="/tmp") as tmp, Postgres(Path(tmp), Path(initdb).parent) as db:
        admin = db.env["GROOT_TEST_POSTGRES"]
        migration_env = {k: v for k, v in test_env.items() if not k.startswith("BOOKS_")}
        migration_env["GROOT_MIGRATION_DSN"] = admin

        def migrate(action, *extra):
            return json.loads(subprocess.check_output(
                [cli, "migrate", action, "--schema", "public", "--json", *extra],
                cwd=project, env=migration_env, timeout=90))

        plan = migrate("plan")
        assert not any(step["requiresDestructiveReview"] for step in plan["migrations"])
        migrate("apply", "--expect", plan["id"])
        assert not migrate("verify")["pending"]
        db.sql("CREATE ROLE books_reader LOGIN; GRANT SELECT ON invoices_payment_plans TO books_reader")
        reader = admin.replace("groot_test@", "books_reader@")
        assert reader != admin
        subprocess.run([cli, "test", "--provider", "invoices/catalog=postgres"], cwd=project,
                       env={**test_env, "GROOT_TEST_POSTGRES": reader}, timeout=420, check=True)
        settings = {"GROOT_INVOICES__CATALOG__PROVIDER": "postgres",
                    "GROOT_INVOICES__POSTGRES__DSN": reader}
        with host(command, settings) as addr:
            owner = MCP(addr, {"Authorization": "Bearer mcp-owner"})
            reviewer = MCP(addr, {"Authorization": "Bearer mcp-reviewer"})
            assert request(addr, PLANS, 200, "owner") == {"counts": [1, 3]}
            assert reviewer.rpc("tools/list")["tools"] == []
            owner.plan(12, 10000, 3, [38000] * 3)
            # Only the disposable catalog is interrupted. A caller without
            # access must still get a denial, never the store's availability.
            db.sql("ALTER TABLE invoices_payment_plans RENAME TO unavailable")
            try:
                assert request(addr, PLANS, 401)["code"] == "groot.unauthenticated"
                assert request(addr, PLANS, 403, "reader")["code"] == "groot.forbidden"
                assert request(addr, PLANS, 503, "owner")["code"] == STORE
                denied = reviewer.rpc("tools/call", name=TOOL, arguments=ARGUMENTS)
                assert denied["isError"] and denied["_meta"]["groot.dev/code"] == "groot.forbidden"
                owner.plan(1, 101, 2, STORE)
                invoice = request(addr, PREVIEW, 200, "reader", {"quantity": 1, "unit_price_paise": 101})
                assert invoice["total_paise"] == 101
            finally:
                db.sql("ALTER TABLE unavailable RENAME TO invoices_payment_plans")
            assert request(addr, PLANS, 200, "owner") == {"counts": [1, 3]}
            owner.plan(12, 10000, 3, [38000] * 3)
        with host(command, {**settings, "BOOKS_TEST_STDIO": "mcp-owner"}, stdio=True) as proc:
            MCP(proc).plan(12, 10000, 3, [38000] * 3)


def policy_source(suffix, with_transport_options=False):
    template = (HERE / f"access.{suffix}.tmpl").read_text()
    lines = []
    variant = False
    for line in template.splitlines(keepends=True):
        if line.strip() == "// BEGIN_TRANSPORT_OPTIONS":
            variant = True
        elif line.strip() == "// END_TRANSPORT_OPTIONS":
            variant = False
        elif with_transport_options or not variant:
            lines.append(line)
    return "".join(lines).replace("__MANIFEST__", (HERE / "manifest.json").read_text().strip())


def install_policy(project, language, env):
    go = language == "go"
    bootstrap = project / ("internal/bootstrap" if go else "src/bootstrap")
    suffix = "go" if go else "ts"
    mapping = bootstrap / "heimdall.permissions.json"
    shutil.copyfile(HERE / "permissions.json", mapping)
    (bootstrap / f"access.{suffix}").write_text(policy_source(suffix))
    app = bootstrap / f"application.{suffix}"
    text = app.read_text()
    if go:
        before, after = "groot.Application{", "groot.Application{\n\tAccess: policy,"
        setup = ["go", "mod", "tidy"]
    else:
        config = project / "tsconfig.json"
        settings = json.loads(config.read_text())
        settings["compilerOptions"]["resolveJsonModule"] = True
        config.write_text(json.dumps(settings))
        text = 'import { policy } from "./access.js"\n' + text
        before, after = "Groot.application({", "Groot.application({ access: policy,"
        setup = ["npm", "install", "--strict-peer-deps", "--ignore-scripts", "--no-audit", "--no-fund", SDK]
    assert text.count(before) == 1
    app.write_text(text.replace(before, after))
    subprocess.run(setup, cwd=project, env=env, check=True)
    if not go:
        # The 0.6.0 SDK resolved a second, incompatible Effect from its own tree.
        subprocess.run(["node", "--input-type=module", "-e", """
            import { strictEqual } from "node:assert"
            import { createRequire } from "node:module"
            const sdk = createRequire(import.meta.resolve("@techsavvyash/heimdall-sdk/effect"))
            const host = createRequire(import.meta.resolve("@groot/typescript-runtime"))
            strictEqual(sdk.resolve("effect"), host.resolve("effect"))
            strictEqual(sdk.resolve("effect"), createRequire(import.meta.url).resolve("effect"))
        """], cwd=project, env=env, check=True)
    return mapping


def build_detached(run, root, project, language, spec, tools, name):
    run("build")
    dist = project / "dist"
    assert json.loads((dist / "contracts/openapi.json").read_text()) == spec
    assert json.loads((dist / "contracts/mcp.json").read_text())["tools"] == tools
    manifest = json.loads((dist / "groot/manifest.json").read_text())
    detached = root / name
    (dist / "app").rename(detached)
    command = [detached / Path(manifest["entrypoint"]).relative_to("dist/app")]
    if language == "typescript":
        command.insert(0, Path(shutil.which("node")).resolve())
    return command


def verify_transport_options(run, root, project, language, mapping):
    suffix = "go" if language == "go" else "ts"
    bootstrap = mapping.parent
    (bootstrap / "heimdall.transport.json").write_text(json.dumps(TRANSPORT_OPTIONS))
    (bootstrap / f"access.{suffix}").write_text(policy_source(suffix, with_transport_options=True))
    shutil.copyfile(HERE / f"host.{suffix}.tmpl", bootstrap / f"host.{suffix}")
    app = bootstrap / f"application.{suffix}"
    if language == "go":
        app.write_text(app.read_text().replace("groot.Application{", "groot.Application{\n\tHTTPMiddleware: httpMiddleware, CORS: browserCORS, Limits: limits,"))
    else:
        app.write_text('import { cors, httpMiddleware, limits } from "./host.js"\n' +
                       app.read_text().replace("Groot.application({", "Groot.application({ cors, httpMiddleware, limits,"))
    permissions = {**PERMISSIONS, **{f"operation:invoices/{name}": "@public" for name in PUBLIC_OPERATIONS}}
    mapping.write_text(json.dumps(permissions))
    run("wire")
    report = json.loads(run("access", "heimdall", "--check", mapping, "--manifest", HERE / "manifest.json", "--json"))
    assert report["valid"] and not report.get("undeclared") and report["staleCount"] == 0, report
    run("contracts", "export")
    run("check")
    spec = json.loads(run("openapi"))
    tools = json.loads(run("mcp", "tools"))["tools"]
    preview, listing = spec["paths"][PREVIEW]["post"], spec["paths"][PLANS]["get"]
    assert preview["security"] == [], preview
    assert listing["security"] == [{"GrootBearer": []}, {"GrootSession": []}], listing
    schemes = spec["components"]["securitySchemes"]
    assert schemes["GrootBearer"]["scheme"] == "bearer"
    assert {key: schemes["GrootSession"][key] for key in ["type", "in", "name"]} == {
        "type": "apiKey", "in": "cookie", "name": "__Host-books",
    }
    tool, = tools
    access = tool["_meta"]["groot.dev/access"]
    assert access["resourceMetadata"] == BOOKS_ORIGIN + MCP_RESOURCE_PATH, access
    assert access["discovery"] == "authorized", access
    command = build_detached(run, root, project, language, spec, tools, "detached-transports")
    verify_transport_host(command, tools, language)
    print(f"Books {language} passed CORS, middleware, route limits, @public, cookies, workspace selection and MCP resource checks", flush=True)


def verify(cli, root, language, installed, postgres, transport_options=False):
    env = {k: v for k, v in os.environ.items() if not k.startswith(("GROOT_", "BOOKS_", "PG"))}
    env.update(GOWORK="off", BOOKS_STATIC_ONLY="1")
    if not installed:
        env["GROOT_FRAMEWORK"] = str(ROOT)
    subprocess.run([cli, "new", "books", "--template", "books", "--lang", language],
                   cwd=root, env=env, check=True)
    project = root / "books"

    def run(*args):
        return subprocess.check_output([cli, *args], cwd=project, env=env)

    # Get the editable inventory before any identity setup or policy declaration.
    template = json.loads(run("access", "heimdall", "--json"))
    assert template == dict.fromkeys(PERMISSIONS, ""), template
    mapping = install_policy(project, language, env)
    run("wire")
    # A syntactically valid new name still needs a corresponding product permission.
    mapping.write_text(json.dumps({**PERMISSIONS, "operation:invoices/plan-splitter": "private.value"}))
    drift = subprocess.run([cli, "access", "heimdall", "--check", mapping, "--manifest", HERE / "manifest.json",
                            "--json"], cwd=project, env=env, capture_output=True)
    assert drift.returncode != 0 and b"private.value" not in drift.stdout + drift.stderr
    assert json.loads(drift.stdout)["undeclared"] == ["operation:invoices/plan-splitter"]
    incomplete = dict(PERMISSIONS)
    del incomplete["operation:invoices/plan-splitter"]
    incomplete["private-value"] = "secret.value"
    mapping.write_text(json.dumps(incomplete))
    for action in (["check", "--json"], ["test"], ["run"], ["build"]):
        failure = subprocess.run([cli, *action], cwd=project, env=env, capture_output=True, timeout=180)
        assert failure.returncode != 0 and b"GRT307" in failure.stdout + failure.stderr, failure
        assert b"private-value" not in failure.stdout + failure.stderr
        if action[0] == "check":
            assert json.loads(failure.stdout)[0]["rule"] == "GRT307"
    shutil.copyfile(HERE / "permissions.json", mapping)
    run("contracts", "export")
    run("check")
    assert json.loads(run("inspect", "--full", "--json"))["irVersion"] == "2.0"
    report = json.loads(run("access", "heimdall", "--check", mapping, "--manifest", HERE / "manifest.json", "--json"))
    assert report["valid"] and not report["missing"] and not report["invalid"] and report["staleCount"] == 0
    spec = json.loads(run("openapi"))
    tools = json.loads(run("mcp", "tools"))["tools"]
    assert spec["security"] == [{"GrootBearer": []}]
    for path, method in [(PLANS, "get"), (PREVIEW, "post")]:
        assert {"401", "403", "503"} <= spec["paths"][path][method]["responses"].keys()
    assert tools[0]["_meta"]["groot.dev/access"]["discovery"] == "authorized"
    public = json.dumps([spec, tools])
    for private in ["BOOKS_TEST_", "person-1", "identity.example.test", "plan.split", "other-session"]:
        assert private not in public
    # Unlike source inspection, native tests start the protected application.
    # A missing credential must fail the starter suite even in Go, where the
    # test can otherwise accidentally build a host without application access.
    test_env = dict(env)
    del test_env["BOOKS_STATIC_ONLY"]
    missing = subprocess.run([cli, "test"], cwd=project, env=test_env, capture_output=True)
    assert missing.returncode and b"BOOKS_TEST_HTTP_SESSION" in missing.stdout + missing.stderr, (
        "protected starter needs a diagnostic for missing test sessions", missing.stderr[-480:])
    test_env.update(BOOKS_TEST_HTTP_SESSION="owner", BOOKS_TEST_MCP_SESSION="mcp-owner")
    subprocess.run([cli, "test"], cwd=project, env=test_env, check=True)
    command = build_detached(run, root, project, language, spec, tools, "detached")
    verify_host(command, tools, language)
    print(f"Books {language} passed Heimdall operation checks, static contracts, native tests, detached HTTP, MCP and stdio", flush=True)
    if postgres:
        verify_postgres(cli, project, command, test_env)
        print(f"Books {language} passed protected PostgreSQL outage and recovery checks", flush=True)
    if transport_options:
        verify_transport_options(run, root, project, language, mapping)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cli", type=Path, required=True)
    parser.add_argument("--installed", action="store_true", help="Use the installed toolkit instead of this checkout")
    parser.add_argument("--postgres", action="store_true", help="Also test access during a disposable PostgreSQL outage")
    parser.add_argument("--transport-options", action="store_true",
                        help="Also test browser CORS, host middleware, route budgets, cookie sessions, workspaces and MCP OAuth metadata")
    parser.add_argument("--language", choices=["go", "typescript", "both"], default="both")
    args = parser.parse_args()
    for language in (["go", "typescript"] if args.language == "both" else [args.language]):
        with TemporaryDirectory(prefix="groot-heimdall-") as scratch:
            verify(args.cli.resolve(strict=True), Path(scratch), language, args.installed, args.postgres,
                   args.transport_options)


if __name__ == "__main__":
    main()
