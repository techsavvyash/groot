"""Exercise the recovery verifier itself on a temporary, isolated database."""
import os
from pathlib import Path
import shutil
import sys
from tempfile import TemporaryDirectory

sys.dont_write_bytecode = True
from postgres import Postgres


def different(server, sql, expected):
    server.sql(sql, "restored")
    try:
        server.compare_restore()
    except RuntimeError as error:
        assert expected in str(error), error
    else:
        raise AssertionError("recovery verifier accepted a divergent restore")


def main():
    binary = os.environ.get("GROOT_PG_BINDIR") or Path(shutil.which("initdb")).parent
    with TemporaryDirectory(prefix="grpg-", dir="/tmp") as tmp:
        with Postgres(Path(tmp), binary) as server:
            server.sql("""
                CREATE SCHEMA "inventory data";
                CREATE TABLE "inventory data".receipts (
                    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
                    scope text NOT NULL, outcome jsonb, UNIQUE(scope));
                INSERT INTO "inventory data".receipts(scope,outcome)
                VALUES ('one','{"units": 12}'),('two',NULL);
                CREATE TABLE audit(message text);
                INSERT INTO audit VALUES ('duplicate'), ('duplicate'), (NULL);""")
            server.backup_and_restore()
            assert server.compare_restore() == 3
            assert server.restored_env()["PGDATABASE"] == "restored"
            assert server.restored_env()["GROOT_TEST_POSTGRES"].startswith("postgresql://groot_test@localhost/restored?")
            different(server, "DELETE FROM audit WHERE ctid=(SELECT ctid FROM audit LIMIT 1)", "data differs")
            server.sql("INSERT INTO audit VALUES ('duplicate')", "restored")
            different(server, """SELECT nextval('"inventory data".receipts_id_seq')""", "data differs")
            server.sql("""SELECT setval('"inventory data".receipts_id_seq',2)""", "restored")
            different(server, "CREATE INDEX unexpected ON audit(message)", "indexes differ")
            server.sql("DROP INDEX unexpected", "restored")
            assert server.compare_restore() == 3
            print("Disposable recovery drill detects row, sequence and index drift")


if __name__ == "__main__":
    main()
