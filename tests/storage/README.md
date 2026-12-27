# Storage and recovery conformance

This is a fixture for Groot. Inventory rules belong to the fixture. The runtime provides transaction and delivery primitives, and the application owns the narrow interfaces used inside a transaction. No service or real database connection is needed to run the recovery verifier.

```sh
python3 tests/storage/recovery.py
python3 tests/storage/postgres.py --restore -- psql -X -c 'SELECT current_database()'
python3 tests/storage/cross.py --schema-only
python3 tests/storage/cross.py --language both
python3 tests/storage/generated.py
(cd tests/storage/go && GOWORK=off python3 ../postgres.py -- go test -race -count=1 ./...)
```

The harness creates a fresh cluster in a private temporary directory, uses a Unix socket, ignores existing PostgreSQL and Groot credentials, and tears down the cluster after each run. Specify a PostgreSQL server installation with `--bindir` or set `GROOT_PG_BINDIR` for the verifier. The child receives `PGHOST`, `PGPORT`, `PGDATABASE`, `PGUSER` and `GROOT_TEST_POSTGRES`. The optional `--after-restore 'command arg'` runs with the restored database as the target. The command is parsed into arguments without invoking a shell.

## Command contract

`scenarios.json` supplies a common dataset and ordered cases for both languages. Treat actor, workspace and the authorization result as trusted outputs of a policy service in the test harness. The only client input is `intent`. Authorize before looking up a receipt, including on replay. Store stable business outcomes separately from the transport response.

The receipt identity is the tuple of workspace, actor, operation including version, and retry key. Compare the SHA-256 digest of the compact UTF-8 JSON array `[operation,sku,units,version]`. The fixture uses ASCII identifiers and bounded integers. Represent the digest as lowercase hex. For example, the first successful command has canonical input `["inventory.reserve.v1","red",3,0]`.

A successful commit saves the stock version, receipt, audit record and versioned outbox event together. After each case, the receipt, audit and outbox counts must each equal `expect.commits`. A failed command cannot consume its retry key. A replay returns the original available units and version even if subsequent commits have changed the current state. Check the final snapshot in workspace and SKU order. No cross-workspace query belongs in the public service.

Keep delivery outside the command transaction. Reclaim only expired leases, reject out-of-date acknowledgments, preserve event IDs during replay, and commit the inbox and consumer's local change together. Local transaction guarantees do not cover external providers. Record ambiguous external results for reconciliation.

## Verify the storage boundary

`go/inventory/command.go` defines the use case and its interfaces without importing the database, protocols or Groot. The memory adapter supplies a draft copy of the state. The PostgreSQL adapter supplies ports bound to one SQL transaction. These use the same scenarios. The Go module under `go/` keeps the PostgreSQL driver out of unrelated services.

The independent `cross.py` verifier checks the rows with SQL. It holds a row lock until PostgreSQL observes two waiting contenders, releases the lock and checks which writes committed. It installs temporary rejecting triggers on receipt, audit and outbox inserts in turn. Every injected failure must preserve the initial state and leave the key free for reuse. Finally it dumps the original database, restores it into a separate database and retries authorized, revoked and conflicting commands. The restored state must remain unchanged.

Run `npm ci` at the repository root before using the TypeScript probe. The harness alternates languages on the same database, swaps caller order and replays receipts after restoration. The standalone `generated.py` exercise also compiles an application, switches between a shared memory adapter and PostgreSQL and checks migration history through the CLI.

For delayed delivery, one probe enqueues a reminder with an absolute timestamp and exits. A fresh relay process in the other language must leave a future reminder untouched and claim due work. The harness compares PostgreSQL's recorded lease start with the requested instant and checks UTC offsets. Each language can also run the exercise on its own.

For commands, each probe reads a single JSON line containing `workspace`, `actor`, `authorized` and `intent`. It returns a JSON line with the stable outcome and, for a successful command or replay, the original available quantity and version. Probes use the test harness's private PostgreSQL socket.

## Read and presentation contract

The same probes accept a separate read request containing trusted `workspace`, `actor`, `authorized` and `canReserve` plus a client `query`. A denied request returns `{"outcome":"forbidden"}` before touching the read port. Callers cannot narrow or widen the authenticated workspace through the query.

Query mode `strong` reads one page of the committed stock table. Mode `projected` explicitly uses the asynchronously refreshed local projection. Rows can be missing or older in that mode, so each result carries its source and each item carries its version. Both modes accept an optional ASCII SKU `prefix`, an exclusive SKU `after` boundary and a `limit` from 1 through 100. Pages use bytewise SKU order within one workspace. The `after` boundary is an ordering parameter, so a subsequent request authorizes the workspace again.

The data presenter supplies quantity, version and currently allowed actions. The screen presenter formats a stock label and supplies the same version and Reserve control. The tool presenter returns concise structured stock entries. All three use one authorized page. A Reserve control still requires a fresh authorized write, and a zero quantity never exposes the control.

The cross-language verifier compares all three presenters with independent SQL state, reads across a known projection lag, and checks convergence after refresh. It also checks that filtering and paging cannot leak another workspace and that reads leave the command write counts unchanged. The generated application drill applies a reviewed additive migration, uses both the older and newer detached artifacts on the expanded database, and restores the schema, data and migration ledger.
