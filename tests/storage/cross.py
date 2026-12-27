"""Check committed database effects independently of both native adapters.

Each command uses a real client process. The fixture shares one database across
targets so a change in language cannot break idempotency after deployment.
"""
import argparse
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
from tempfile import TemporaryDirectory
import time

sys.dont_write_bytecode = True
from postgres import Postgres

HERE = Path(__file__).resolve().parent
FIXTURE = json.loads((HERE / "scenarios.json").read_text())
OPERATION = FIXTURE["operation"]
COUNTS = """
SELECT (SELECT count(*) FROM inventory_receipts),
       (SELECT count(*) FROM inventory_audit),
       (SELECT count(*) FROM groot_outbox)"""
STOCK = """
SELECT coalesce(json_agg(r ORDER BY workspace,sku), '[]') FROM inventory_stock r"""
FACTS = """
SELECT coalesce(json_agg(row_to_json(f) ORDER BY workspace,sku,version), '[]')
FROM (SELECT r.workspace,r.actor,r.operation,r.retry_key,r.intent_hash,r.available,
             r.version,r.event_id,a.sku,a.units,o.payload,o.event_type,o.event_version
        FROM inventory_receipts r
        JOIN inventory_audit a USING (workspace,actor,operation,retry_key,event_id,version)
        JOIN groot_outbox o USING (workspace,event_id)) f"""


def prepare(server):
    """Reset only the throwaway cluster created in main()."""
    seed = json.dumps(FIXTURE["seed"]).replace("'", "''")
    server.sql(f"""
        TRUNCATE groot_inbox, groot_replay_audit, inventory_projection,
                 inventory_receipts, inventory_audit, groot_outbox, inventory_stock;
        INSERT INTO inventory_stock
        SELECT * FROM jsonb_populate_recordset(NULL::inventory_stock, '{seed}'::jsonb)""")
    assert server.sql(COUNTS) == "0|0|0"


def check_counts(server, n, db="groot"):
    expected = "|".join([str(n)] * 3)
    if server.sql(COUNTS, db) != expected:
        raise AssertionError("expected exactly one receipt, audit entry and event per committed command")


def verify_facts(server, committed, db="groot"):
    facts = json.loads(server.sql(FACTS, db))
    assert len(facts) == len(committed), "the receipt, audit and outbox identities do not agree"
    for row in facts:
        key = (row["workspace"], row["actor"], row["operation"], row["retry_key"])
        case = committed[key]
        intent, want = case["intent"], case["expect"]
        canonical = json.dumps([OPERATION, intent["sku"], intent["units"], intent["version"]], separators=(",", ":"))
        assert row["intent_hash"] == hashlib.sha256(canonical.encode()).hexdigest()
        assert row["event_type"] == "inventory.reserved" and row["event_version"] == 1
        payload = {"sku": intent["sku"], "units": intent["units"], "available": want["available"], "version": want["version"]}
        assert row["payload"] == payload, "event envelope differs from its committed intent or result"
        assert all(row[k] == v for k, v in payload.items()), "mismatched receipt and audit values"


def execute(probe, request, env):
    result = subprocess.run(probe, env=env, input=json.dumps(request) + "\n",
                            text=True, capture_output=True, timeout=40, cwd=HERE)
    if result.returncode or len(result.stdout.splitlines()) != 1:
        raise AssertionError(f"{Path(probe[0]).name} probe failed or violated its JSON stream contract (exit {result.returncode})")
    return json.loads(result.stdout)


def run(probe, case, env):
    keys = ("workspace", "actor", "authorized", "intent", "query", "canReserve")
    request = {key: case[key] for key in keys if key in case}
    actual = execute(probe, request, env)
    public = {"outcome", "mode", "data", "screen", "tool"} if "query" in request else {"outcome", "available", "version"}
    assert set(actual).issubset(public), "unexpected detail in public result"
    return actual


def expect(probe, case, env):
    actual = run(probe, case, env)
    want = {k: v for k, v in case["expect"].items() if k != "commits"}
    assert actual == want, f"{case['name']}: got {actual}, expected {want}"


def ordered(server, probes):
    prepare(server)
    committed = {}
    for index, case in enumerate(FIXTURE["cases"]):
        previous = server.sql(STOCK)
        expect(probes[index % len(probes)], case, server.env)
        check_counts(server, case["expect"]["commits"])
        if case["expect"]["outcome"] == "committed":
            committed[(case["workspace"], case["actor"], OPERATION, case["intent"]["key"])] = case
        elif server.sql(STOCK) != previous:
            raise AssertionError("failed command or replay modified stock")
    assert json.loads(server.sql(STOCK)) == FIXTURE["final"]
    verify_facts(server, committed)
    print(f"Verified {len(FIXTURE['cases'])} commands and {len(committed)} atomic commits via independent SQL queries", flush=True)
    return committed


@contextmanager
def hold_stock(server):
    # Keep a real row locked while both clients attempt to write. Merely
    # starting two processes together does not prove overlapping transactions.
    sql = subprocess.Popen([server.bin / "psql", "-XAtq", "-v", "ON_ERROR_STOP=1"],
                           env=server.env, stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
    try:
        sql.stdin.write("BEGIN; SELECT 1 FROM inventory_stock WHERE workspace='north' AND sku='red' FOR UPDATE;\n")
        sql.stdin.flush()
        assert sql.stdout.readline().strip() == "1"
        yield
    finally:
        sql.communicate("ROLLBACK;\n", timeout=8)
        if sql.returncode:
            raise RuntimeError("failed to release test lock")


def contend(server, probes):
    first = FIXTURE["cases"][1]
    for mode in ("duplicate", "mismatched", "competing"):
        prepare(server)
        second = {**first, "intent": dict(first["intent"])}
        if mode == "mismatched":
            second["intent"]["units"] = 4
        elif mode == "competing":
            second["intent"]["key"] = "order99"
        with ThreadPoolExecutor(max_workers=2) as pool:
            with hold_stock(server):
                tasks = [pool.submit(run, probes[i % len(probes)], cmd, server.env)
                         for i, cmd in enumerate((first, second))]
                deadline = time.monotonic() + 20
                while int(server.sql("""SELECT count(*) FROM pg_stat_activity
                                        WHERE datname=current_database() AND wait_event_type='Lock'""")) < 2:
                    if time.monotonic() > deadline or any(t.done() for t in tasks):
                        raise AssertionError(f"{mode}: did not observe both contenders waiting on independent connections")
                    time.sleep(0.05)
            results = [f.result() for f in tasks]
        want = {"duplicate": "replayed", "mismatched": "key_conflict", "competing": "version_conflict"}[mode]
        assert sorted(row["outcome"] for row in results) == sorted(["committed", want]), (mode, results)
        winner = next(row for row in results if row["outcome"] == "committed")
        assert winner["version"] == 1 and winner["available"] in ([6, 7] if mode == "mismatched" else [7])
        if mode == "duplicate":
            assert all(r["available"] == 7 and r["version"] == 1 for r in results)
        assert server.sql("SELECT available,version FROM inventory_stock WHERE workspace='north' AND sku='red'") == f"{winner['available']}|1"
        check_counts(server, 1)
        print(f"Verified overlapping {mode} writers", flush=True)


def rollback(server, probes):
    first = FIXTURE["cases"][1]
    server.sql("""CREATE OR REPLACE FUNCTION groot_abort_insert() RETURNS trigger LANGUAGE plpgsql AS
                  $$ BEGIN RAISE EXCEPTION 'confidential rollback sentinel'; END $$""")
    for table in ("inventory_receipts", "inventory_audit", "groot_outbox"):
        for probe in probes:
            prepare(server)
            initial = server.sql(STOCK)
            server.sql(f"CREATE TRIGGER stop_write BEFORE INSERT ON {table} FOR EACH ROW EXECUTE FUNCTION groot_abort_insert()")
            try:
                assert run(probe, first, server.env) == {"outcome": "unavailable"}, f"unsafe failure at {table}"
            finally:
                server.sql(f"DROP TRIGGER stop_write ON {table}")
            check_counts(server, 0)
            assert server.sql(STOCK) == initial, f"partial stock update at {table}"
            expect(probe, first, server.env)
            check_counts(server, 1)
    server.sql("DROP FUNCTION groot_abort_insert()")
    print("Receipt, audit and event failures roll back all writes and allow safe retry", flush=True)


def check_restore(server, probes, committed):
    server.backup_and_restore()
    assert server.compare_restore() >= 8
    for probe in probes:
        expect(probe, FIXTURE["cases"][2], server.restored_env())
        expect(probe, FIXTURE["cases"][3], server.restored_env())
        expect(probe, FIXTURE["cases"][4], server.restored_env())
    verify_facts(server, committed, "restored")
    assert server.compare_restore() >= 8
    print("Restored receipts support authorized replay without changing committed effects", flush=True)


def check_reads(server, probes):
    prepare(server)
    server.sql("INSERT INTO inventory_projection(workspace,sku,available,version) VALUES ('north','red',10,0)")
    expect(probes[0], FIXTURE["cases"][1], server.env)
    assert server.sql("SELECT available,version FROM inventory_stock WHERE workspace='north' AND sku='red'") == "7|1"
    assert server.sql("SELECT available,version FROM inventory_projection WHERE workspace='north' AND sku='red'") == "10|0"

    def expected(mode, rows, can_reserve=True):
        facts, screen, tool = [], [], []
        for sku, quantity, version in rows:
            reserve = can_reserve and quantity > 0
            facts.append(dict(sku=sku, available=quantity, version=version,
                              actions=["reserve"] if reserve else []))
            screen.append(dict(label=f"{sku} · {quantity} available", version=version, reserve=reserve))
            tool.append(dict(sku=sku, available=quantity, version=version, reserve=reserve))
        return dict(outcome="ok", mode=mode, data=facts, screen=screen, tool=tool)

    def request(probe, mode="strong", *, workspace="north", can_reserve=True, allowed=True, **query):
        return run(probe, dict(actor="reader", workspace=workspace, authorized=allowed, canReserve=can_reserve,
                               query={"mode": mode, "limit": 20, **query}), server.env)

    for probe in probes:
        assert request(probe, allowed=False) == {"outcome": "forbidden"}
        assert request(probe, limit=0) == {"outcome": "invalid"}
        assert request(probe, mode="unknown") == {"outcome": "invalid"}
        assert request(probe, prefix="' OR true") == {"outcome": "invalid"}
        assert request(probe) == expected("strong", [("blue", 2, 7), ("red", 7, 1)])
        assert request(probe, limit=1) == expected("strong", [("blue", 2, 7)])
        assert request(probe, after="blue") == expected("strong", [("red", 7, 1)])
        assert request(probe, prefix="bl", can_reserve=False) == expected("strong", [("blue", 2, 7)], False)
        assert request(probe, workspace="south") == expected("strong", [("red", 6, 0)])
        assert request(probe, workspace="south", prefix="blue") == expected("strong", [])
        assert request(probe, mode="projected") == expected("projected", [("red", 10, 0)])
        assert request(probe, mode="projected", workspace="south") == expected("projected", [])

    server.sql("""UPDATE inventory_projection p SET
        available=(event.payload->>'available')::integer,
        version=(event.payload->>'version')::bigint
        FROM groot_outbox event WHERE p.workspace=event.workspace AND p.sku=event.payload->>'sku'""")
    for probe in probes:
        assert request(probe, mode="projected") == expected("projected", [("red", 7, 1)])
    check_counts(server, 1)
    print("Scoped read, freshness, ordering and all three presentations agreed", flush=True)


def check_reminders(server, probes):
    """Commit with one client, restart in the other language, use real database time."""
    for i, writer in enumerate(probes):
        prepare(server)
        relay = probes[(i + 1) % len(probes)]
        later = {"id": "later", "after": "2099-06-01T18:50:00.345+05:30"}
        assert execute(writer, {"schedule": later}, server.env) == "later"
        assert execute(relay, {"claim": True}, server.env) == []
        # A slow process startup can cross the deadline. The stored lease records
        # the exact PostgreSQL statement time, independently of client clocks.
        after = server.sql("""SELECT to_char((statement_timestamp() + interval '600 milliseconds')
                              AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"')""")
        assert execute(writer, {"schedule": {"id": "due", "after": after}}, server.env) == "due"
        deadline = time.monotonic() + 15
        while not (claimed := execute(relay, {"claim": True}, server.env)):
            assert time.monotonic() < deadline, "scheduled delivery never became due"
            time.sleep(0.05)
        assert claimed == ["due"], claimed
        assert server.sql(f"""SELECT attempts, available_at = GREATEST(created_at, '{after}'::timestamptz),
                             lease_until - interval '30 seconds' >= available_at
                             FROM groot_outbox WHERE event_id='due'""") == "1|t|t"
        assert server.sql("""SELECT attempts, available_at = '2099-06-01T13:20:00.345Z'::timestamptz,
                            lease_token IS NULL FROM groot_outbox WHERE event_id='later'""") == "0|t|t"
    print("Fresh relay processes respect scheduled instants and skip future work", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--language", choices=("go", "typescript", "both"), default="both")
    parser.add_argument("--schema-only", action="store_true", help="Verify the shared migration, seed and restore harness")
    args = parser.parse_args()
    binary = os.environ.get("GROOT_PG_BINDIR") or str(Path(shutil.which("initdb")).parent)
    with TemporaryDirectory(prefix="grpg-", dir="/tmp") as tmp:
        root = Path(tmp)
        probes = []
        if not args.schema_only:
            if args.language in ("go", "both"):
                command = str(root / "go-probe")
                subprocess.run(["go", "build", "-o", command, "./cmd/probe"], cwd=HERE / "go",
                               env={**os.environ, "GOWORK": "off"}, check=True)
                probes.append([command])
            if args.language in ("typescript", "both"):
                probes.append(["node", str(HERE / "typescript/probe.ts")])
        with Postgres(root, binary) as server:
            server.sql((HERE.parents[1] / "runtimes/go/storage/postgres.sql").read_text())
            server.sql((HERE / "migrations/001_inventory.sql").read_text())
            if args.schema_only:
                prepare(server)
                assert len(json.loads(server.sql(STOCK))) == len(FIXTURE["seed"])
                with hold_stock(server):
                    assert server.sql(COUNTS) == "0|0|0"
                server.backup_and_restore()
                assert server.compare_restore() >= 8
                print("Inventory migration, seed, row locking and restore passed")
                return
            check_reminders(server, probes)
            contend(server, probes)
            rollback(server, probes)
            committed = ordered(server, probes)
            if len(probes) > 1:
                # Switch the language receiving every command, then keep its
                # durable results to verify both clients after a real restore.
                committed = ordered(server, list(reversed(probes)))
            check_restore(server, probes, committed)
            check_reads(server, probes)


if __name__ == "__main__":
    main()
