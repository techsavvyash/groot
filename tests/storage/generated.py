"""Serve a real generated service against two implementations of two ports."""
import json
import os
from pathlib import Path
import shutil
import socket
import subprocess
import sys
from tempfile import TemporaryDirectory, TemporaryFile
import time
from urllib.error import URLError
from urllib.request import Request, urlopen

sys.dont_write_bytecode = True
from postgres import Postgres

ROOT = Path(__file__).resolve().parents[2]
SELECTOR = "GROOT_PAYMENTS__REPOSITORY__PROVIDER"
SECRET = "GROOT_PAYMENTS__POSTGRES__DSN"
GO_RULE = '''package app

import (
    "context"
    "errors"

    "example.com/shop/internal/payments/ports/outbound"
)

type Quote struct {
    writer outbound.PaymentStore
    reader outbound.RefundStore
}

func NewQuote(writer outbound.PaymentStore, reader outbound.RefundStore) *Quote {
    return &Quote{writer, reader}
}

func (q *Quote) Execute(ctx context.Context, value string) (string, error) {
    if value != "read" {
        if err := q.writer.Save(ctx, "invoice", value); err != nil {
            return "", err
        }
    }
    result, found, err := q.reader.Load(ctx, "invoice")
    if err != nil {
        return "", err
    }
    if !found {
        return "", errors.New("no invoice")
    }
    return result, nil
}
'''

GO_TEST = '''package app

import (
    "context"
    "testing"
)

type testStore map[string]string

func (s testStore) Save(_ context.Context, key, value string) error { s[key] = value; return nil }
func (s testStore) Load(_ context.Context, key string) (string, bool, error) {
    v, ok := s[key]
    return v, ok, nil
}

func TestQuote(t *testing.T) {
    store := testStore{}
    service := NewQuote(store, store)
    if got, err := service.Execute(t.Context(), "parcel"); err != nil || got != "parcel" {
        t.Fatalf("got %q, %v", got, err)
    }
}
'''


def serve(app, binary, env, expected, *, missing_schema=False):
    with socket.socket() as reserve:
        reserve.bind(("127.0.0.1", 0))
        address = "127.0.0.1:" + str(reserve.getsockname()[1])
    with TemporaryFile() as log:
        server = subprocess.Popen(binary, cwd=app, env={**env, "GROOT_ADDR": address},
                                  stdout=log, stderr=subprocess.STDOUT)
        try:
            if missing_schema:
                assert server.wait(timeout=15) != 0, "unmigrated database was accepted"
                return
            deadline = time.monotonic() + 20
            while time.monotonic() < deadline:
                assert server.poll() is None, "host failed during startup"
                try:
                    with urlopen("http://" + address + "/healthz", timeout=1) as response:
                        if response.status == 200:
                            break
                except URLError:
                    pass
                time.sleep(0.1)
            else:
                raise AssertionError("host did not become ready")
            for value, result in expected:
                request = Request("http://" + address + "/v1/payments/quote",
                                  json.dumps({"value": value}).encode(), {"Content-Type": "application/json"})
                with urlopen(request, timeout=5) as response:
                    assert json.load(response)["result"] == result
        finally:
            running = server.poll() is None
            if running:
                server.terminate()
            try:
                server.wait(timeout=10)
            except subprocess.TimeoutExpired:
                server.kill()
                server.wait()
                raise
            log.seek(0)
            output = log.read()
            assert not env.get(SECRET) or env[SECRET].encode() not in output, "DSN in server logs"
            if not missing_schema:
                assert server.returncode == 0, f"server exited with status {server.returncode}"


def check(work, cli, pg):
    env = {k: v for k, v in os.environ.items() if not k.startswith(("GROOT_", "PG"))}
    env.update(GOWORK="off", GROOT_FRAMEWORK=str(ROOT))
    app = work / "shop"
    subprocess.run([cli, "new", "shop", "--lang", "go"], cwd=work, env=env, check=True)

    def run(*args, fail=False, **settings):
        result = subprocess.run([cli, *args], cwd=app, env={**env, **settings},
                                text=True, capture_output=True, timeout=180)
        for key in (SECRET, "GROOT_MIGRATION_DSN"):
            if key in settings:
                assert settings[key] not in result.stdout + result.stderr, "CLI leaked a database connection"
        assert (result.returncode != 0) == fail, (args, result.stderr[:500])
        return result.stdout

    run("generate", "service", "payments/quote")
    for name in ("payment-store", "refund-store"):
        run("generate", "port", "outbound", "payments/" + name)
    run("generate", "adapter", "outbound", "payments/memory", "--family", "repository",
        "--implements", "PaymentStore,RefundStore", "--default")
    run("generate", "adapter", "outbound", "payments/postgres", "--family", "repository",
        "--driver", "postgres")
    run("generate", "http", "payments/quote")
    (app / "internal/payments/app/quote.go").write_text(GO_RULE)
    (app / "internal/payments/app/quote_test.go").write_text(GO_TEST)
    run("wire")
    run("config", "sync")
    run("check")
    run("test")
    run("build")
    binary = [app / "service"]
    run("config", "validate", "--env", "test")
    run("config", "validate", "--env", "test", fail=True, **{SELECTOR: "postgres"})
    db = {SELECTOR: "postgres", SECRET: pg.env["GROOT_TEST_POSTGRES"]}
    run("config", "validate", "--env", "test", **db)
    run("config", "explain", "payments.postgres.dsn", "--json", **db)
    serve(app, binary, env, [("temporary", "temporary"), ("read", "temporary")])
    serve(app, binary, {**env, **db}, [], missing_schema=True)
    migration, = app.glob("internal/payments/adapters/outbound/postgres/*.sql")
    operator = {"GROOT_MIGRATION_DSN": db[SECRET]}

    def migrate(action, *args, fail=False):
        return run("migrate", action, "--json", "--schema", "public", *args, fail=fail,
                   **({} if action == "plan" else operator))

    plan = json.loads(migrate("plan"))
    step, = plan["migrations"]
    assert step["file"] == migration.relative_to(app).as_posix(), step
    assert json.loads(migrate("status"))["pending"] == [step]
    migrate("verify", fail=True)
    migrate("apply", "--expect", "incorrect", fail=True)
    assert pg.sql("SELECT to_regclass('groot_schema_migrations') IS NULL") == "t"
    migrate("apply", "--expect", plan["id"])
    assert len(json.loads(migrate("verify"))["applied"]) == 1
    migrate("apply", "--expect", plan["id"])
    initial = migration.read_bytes()
    migration.write_bytes(initial + b"\n-- history drift\n")
    migrate("verify", fail=True)
    migration.write_bytes(initial)
    serve(app, binary, {**env, **db}, [("first", "first"), ("saved", "saved")])
    serve(app, binary, {**env, **db}, [("read", "saved")])
    serve(app, binary, env, [("temporary", "temporary")])
    assert pg.sql("SELECT store_value FROM payments_postgres_entries WHERE store_key='invoice'") == "saved"
    pg.backup_and_restore()
    pg.compare_restore()
    restored = pg.env["GROOT_TEST_RESTORED"]
    operator["GROOT_MIGRATION_DSN"] = restored
    migrate("verify")
    serve(app, binary, {**env, **db, SECRET: restored}, [("read", "saved")])
    print("Generated service passed memory identity, migration review, persistence and restore", flush=True)


if __name__ == "__main__":
    bindir = os.environ.get("GROOT_PG_BINDIR") or str(Path(shutil.which("initdb")).parent)
    with TemporaryDirectory(prefix="grapp-", dir="/tmp") as scratch:
        work = Path(scratch)
        cli = work / "groot"
        subprocess.run(["go", "build", "-o", cli, "./cmd/groot"], cwd=ROOT, check=True)
        with Postgres(work, bindir) as postgres:
            check(work, cli, postgres)
