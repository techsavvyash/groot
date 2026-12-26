"""Serve a real generated service against two implementations of two ports."""
import argparse
import json
import os
from pathlib import Path
import shutil
import re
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
TS_RULE = '''import { Effect } from "effect"
import { PaymentStore } from "../ports/outbound/payment-store.js"
import { RefundStore } from "../ports/outbound/refund-store.js"

export const QuoteService = Effect.gen(function* () {
  const writer = yield* PaymentStore
  const reader = yield* RefundStore
  return {
    execute: (value: string) => Effect.gen(function* () {
      if (value !== "read") yield* writer.save("invoice", value)
      const stored = yield* reader.load("invoice")
      if (stored === undefined) return yield* Effect.fail(new Error("no invoice"))
      return stored
    })
  }
})
'''
TS_TEST = '''import { test } from "node:test"
import assert from "node:assert/strict"
import { Effect } from "effect"
import { QuoteService } from "../dist/modules/payments/app/quote.js"
import { PaymentStore } from "../dist/modules/payments/ports/outbound/payment-store.js"
import { RefundStore } from "../dist/modules/payments/ports/outbound/refund-store.js"

test("round trip through both ports", async () => {
  const rows = new Map()
  const store = {
    save: (key, value) => Effect.sync(() => { rows.set(key, value) }),
    load: key => Effect.sync(() => rows.get(key)),
  }
  const run = Effect.flatMap(QuoteService, q => q.execute("parcel")).pipe(
    Effect.provideService(PaymentStore, store),
    Effect.provideService(RefundStore, store)
  )
  assert.equal(await Effect.runPromise(run), "parcel")
})
'''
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


def check(work, cli, pg, language, development):
    env = {k: v for k, v in os.environ.items() if not k.startswith(("GROOT_", "PG"))}
    env.update(GOWORK="off")
    if development:
        env["GROOT_FRAMEWORK"] = str(ROOT)
    go = language == "go"
    app = work / "shop"
    subprocess.run([cli, "new", "shop", "--lang", language], cwd=work, env=env, check=True)
    assert (app / ".groot/runtime/manifest.json").exists() != development

    def run(*args, fail=False, **settings):
        result = subprocess.run([cli, *args], cwd=app, env={**env, **settings},
                                text=True, capture_output=True, timeout=180)
        for key in (SECRET, "GROOT_MIGRATION_DSN"):
            if key in settings:
                assert settings[key] not in result.stdout + result.stderr, "CLI leaked a database connection"
        assert (result.returncode != 0) == fail, (args, result.stderr[:800], result.stdout[:400])
        return result.stdout

    run("generate", "service", "payments/quote")
    for name in ("payment-store", "refund-store"):
        run("generate", "port", "outbound", "payments/" + name)
    run("generate", "adapter", "outbound", "payments/memory", "--family", "repository",
        "--implements", "PaymentStore,RefundStore", "--default")
    run("generate", "adapter", "outbound", "payments/postgres", "--family", "repository",
        "--driver", "postgres")
    run("generate", "http", "payments/quote")
    if go:
        (app / "internal/payments/app/quote.go").write_text(GO_RULE)
        (app / "internal/payments/app/quote_test.go").write_text(GO_TEST)
    else:
        (app / "src/modules/payments/app/quote.ts").write_text(TS_RULE)
        (app / "test/payments-quote.test.mjs").write_text(TS_TEST)
        subprocess.run(["npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund"], cwd=app,
                       env=env, timeout=180, check=True)
    lockfile = app / ("go.sum" if go else "package-lock.json")
    lock = lockfile.read_bytes()
    if go:
        assert "github.com/jackc/pgx/v5 v" in lock.decode()
        if not development:
            assert "./.groot/runtime/go" in (app / "go.mod").read_text()
        subprocess.run(["go", "mod", "verify"], cwd=app, env=env, timeout=180, check=True)
    else:
        packages = json.loads(lock)["packages"]
        assert packages["node_modules/@effect/sql-pg"]["version"]
        storage_lock = packages["node_modules/@groot/typescript-storage"]
        if not development:
            assert storage_lock["link"] and storage_lock["resolved"] == ".groot/runtime/typescript/storage"
        else:
            assert "typescript-storage" in storage_lock["resolved"]

    run("wire")
    run("config", "sync")
    run("check")
    run("test")
    run("build")
    detached = work / "deployed app"
    shutil.copytree(app / "dist/app", detached)
    assert not any(p.is_symlink() for p in detached.rglob("*"))
    binary = [detached / "service"] if go else ["node", "index.js"]
    if not go:
        assert (detached / "node_modules/@groot/typescript-storage/dist/index.js").exists()
        assert not (detached / "node_modules/@groot/typescript-runtime/storage").exists()
    run("config", "validate", "--env", "test")
    run("config", "validate", "--env", "test", fail=True, **{SELECTOR: "postgres"})
    db = {SELECTOR: "postgres", SECRET: pg.env["GROOT_TEST_POSTGRES"]}
    run("config", "validate", "--env", "test", **db)
    run("config", "explain", "payments.postgres.dsn", "--json", **db)
    serve(detached, binary, env, [("temporary", "temporary"), ("read", "temporary")])
    serve(detached, binary, {**env, **db}, [], missing_schema=True)
    source = "internal" if go else "src/modules"
    migration, = app.glob(source + "/payments/adapters/outbound/postgres/*.sql")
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
    serve(detached, binary, {**env, **db}, [("first", "first"), ("saved", "saved")])
    serve(detached, binary, {**env, **db}, [("read", "saved")])
    serve(detached, binary, env, [("temporary", "temporary")])
    assert pg.sql("SELECT store_value FROM payments_postgres_entries WHERE store_key='invoice'") == "saved"
    assert lockfile.read_bytes() == lock, "build rewrote the generated lock"
    assert json.loads(run("doctor", "--json"))["valid"]
    if not go and not development:
        corrupted = json.loads(lock)
        corrupted["packages"]["node_modules/@groot/typescript-storage"]["resolved"] = ".groot/runtime/typescript/missing"
        lockfile.write_text(json.dumps(corrupted))
        try:
            run("doctor", "--json", fail=True)
            run("build", fail=True)
        finally:
            lockfile.write_bytes(lock)
        assert json.loads(run("doctor", "--json"))["valid"]

    expansion = migration.with_name("002_add_writer_revision.sql")
    expansion.write_text("ALTER TABLE payments_postgres_entries ADD COLUMN writer_revision text;\n")
    run("doctor", "--json", fail=True)
    expanded_plan = json.loads(migrate("plan"))
    earlier, additive = expanded_plan["migrations"]
    assert earlier == step and not additive["requiresDestructiveReview"]
    assert additive["file"] == expansion.relative_to(app).as_posix()
    assert json.loads(migrate("status"))["pending"] == [additive]
    migrate("verify", fail=True)
    migrate("apply", "--expect", plan["id"], fail=True)
    assert pg.sql("SELECT count(*) FROM groot_schema_migrations") == "1"
    migrate("apply", "--expect", expanded_plan["id"])
    assert len(json.loads(migrate("verify"))["applied"]) == 2
    assert pg.sql("SELECT coalesce(writer_revision, 'old') FROM payments_postgres_entries WHERE store_key='invoice'") == "old"
    serve(detached, binary, {**env, **db}, [("read", "saved"), ("old-window", "old-window")])

    adapter = migration.parent / "postgres.go" if go else migration.parent.with_suffix(".ts")
    updated, count = re.subn(
        r"(INSERT INTO payments_postgres_entries\(store_key,store_value)\)(\s+VALUES\s*\([^)]*)\)",
        r"\1,writer_revision)\2,'v2')", adapter.read_text(),
    )
    assert count == 1, "generated adapter no longer uses the expected static INSERT"
    assert updated.count("SET store_value=EXCLUDED.store_value") == 1
    adapter.write_text(updated.replace("SET store_value=EXCLUDED.store_value",
                                       "SET store_value=EXCLUDED.store_value,writer_revision=EXCLUDED.writer_revision"))
    run("doctor", "--json", fail=True)
    run("build")
    assert json.loads(run("doctor", "--json"))["valid"]
    assert lockfile.read_bytes() == lock, "expanded build rewrote the generated lock"
    newer = work / "expanded app"
    shutil.copytree(app / "dist/app", newer)
    assert not any(p.is_symlink() for p in newer.rglob("*"))
    newer_binary = [newer / "service"] if go else ["node", "index.js"]
    serve(newer, newer_binary, {**env, **db}, [("read", "old-window"), ("new-window", "new-window")])
    serve(detached, binary, {**env, **db}, [("read", "new-window"), ("rollback-window", "rollback-window")])
    serve(newer, newer_binary, {**env, **db}, [("read", "rollback-window")])
    assert pg.sql("SELECT store_value,writer_revision FROM payments_postgres_entries WHERE store_key='invoice'") == "rollback-window|v2"

    pg.backup_and_restore()
    pg.compare_restore()
    restored = pg.env["GROOT_TEST_RESTORED"]
    operator["GROOT_MIGRATION_DSN"] = restored
    restored_ledger = json.loads(migrate("verify"))["applied"]
    assert len(restored_ledger) == 2
    for release, command in ((detached, binary), (newer, newer_binary)):
        serve(release, command, {**env, **db, SECRET: restored}, [("read", "rollback-window")])
    assert pg.sql("SELECT store_value,writer_revision FROM payments_postgres_entries WHERE store_key='invoice'",
                  db="restored") == "rollback-window|v2"
    print(language, "generated service passed memory identity, additive rollback window and restore", flush=True)

if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--language", choices=("go", "typescript", "both"), default="both")
    parser.add_argument("--development", action="store_true")
    parser.add_argument("--cli", type=Path)
    options = parser.parse_args()
    binary = shutil.which("initdb")
    bindir = os.environ.get("GROOT_PG_BINDIR") or (str(Path(binary).parent) if binary else None)
    if not bindir:
        parser.error("install PostgreSQL server tools or set GROOT_PG_BINDIR")
    with TemporaryDirectory(prefix="grapp-", dir="/tmp") as scratch:
        work = Path(scratch)
        cli = options.cli.resolve() if options.cli else work / "groot"
        if not options.cli:
            subprocess.run(["go", "build", "-o", cli, "./cmd/groot"], cwd=ROOT, check=True)
        for target in ("go", "typescript") if options.language == "both" else [options.language]:
            folder = work / target
            folder.mkdir()
            with Postgres(folder, bindir) as postgres:
                check(folder, cli, postgres, target, options.development)
