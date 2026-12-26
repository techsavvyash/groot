"""Run a contract suite on a disposable, private PostgreSQL instance.

No shared connection strings, TCP listener, or existing databases are used.
The server, socket and backups belong to one temporary directory.
"""
import argparse
import json
import os
from pathlib import Path
import shlex
import shutil
import subprocess
import sys
from tempfile import TemporaryDirectory
from urllib.parse import urlencode


class Postgres:
    def __init__(self, root, bindir):
        self.bin = Path(bindir)
        for command in ("pg_ctl", "initdb", "createdb", "psql", "pg_dump", "pg_restore"):
            if not (self.bin / command).is_file():
                raise RuntimeError(f"missing PostgreSQL utility {self.bin / command}")
        self.data = root / "cluster"
        self.log = root / "server.log"
        self.backup = root / "snapshot.dump"
        # Use a short socket path for macOS. The parent is mode 0700.
        self.socket = root
        self.env = {k: v for k, v in os.environ.items() if not k.startswith(("PG", "GROOT_"))}
        self.env.update(PGHOST=str(self.socket), PGPORT="5432", PGUSER="groot_test", PGDATABASE="postgres")
        self.env["PATH"] = str(self.bin) + os.pathsep + self.env["PATH"]

    def run(self, tool, *args):
        result = subprocess.run([self.bin / tool, *args], env=self.env, capture_output=True, text=True)
        if result.returncode:
            raise RuntimeError(f"{tool} failed: {result.stderr.strip()}")
        return result.stdout.strip()

    def create(self, name):
        self.run("createdb", name)
        return f"postgresql://groot_test@localhost/{name}?" + urlencode({"host": str(self.socket), "sslmode": "disable"})

    def sql(self, query, db="groot"):
        return self.run("psql", "-X", "-A", "-t", "-v", "ON_ERROR_STOP=1", "-d", db, "-c", query)

    def __enter__(self):
        self.run("initdb", "-D", self.data, "--username=groot_test", "--encoding=UTF8",
                 "--no-locale", "--auth-local=trust", "--auth-host=reject")
        with (self.data / "postgresql.conf").open("a") as out:
            out.write("\nlisten_addresses = ''\n")
            out.write(f"unix_socket_directories = '{self.socket}'\n")
            out.write("unix_socket_permissions = 0700\n")
        self.run("pg_ctl", "-D", self.data, "-l", self.log, "-w", "-t", "30", "start")
        try:
            self.env["GROOT_TEST_POSTGRES"] = self.create("groot")
            self.env["PGDATABASE"] = "groot"
            if self.sql("SHOW listen_addresses") or self.sql("SELECT inet_server_addr() IS NULL") != "t":
                raise RuntimeError("expected isolated Unix socket")
            return self
        except BaseException:
            self.stop()
            raise

    def stop(self):
        self.run("pg_ctl", "-D", self.data, "-m", "fast", "-w", "-t", "30", "stop")

    def __exit__(self, *unused):
        self.stop()

    def backup_and_restore(self):
        self.run("pg_dump", "--format=custom", "--no-owner", "--file", self.backup, "groot")
        self.env["GROOT_TEST_RESTORED"] = self.create("restored")
        self.run("pg_restore", "--exit-on-error", "--single-transaction", "--no-owner",
                 "--dbname=restored", self.backup)

    def compare_restore(self):
        # Compare data as multisets, including duplicate rows and nulls. Native
        # type formatting and sequence state are compared on the same server.
        user_schema = "n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'"
        metadata = {
            "columns": """SELECT table_schema, table_name, column_name, data_type,
                          is_nullable, column_default, numeric_precision, numeric_scale,
                          character_maximum_length, is_identity, is_generated
                          FROM information_schema.columns
                          WHERE table_schema !~ '^pg_' AND table_schema <> 'information_schema'
                          ORDER BY table_schema, table_name, ordinal_position""",
            "constraints": f"""SELECT n.nspname, t.relname, c.conname, pg_get_constraintdef(c.oid)
                           FROM pg_constraint c JOIN pg_namespace n ON n.oid = c.connamespace
                           LEFT JOIN pg_class t ON t.oid = c.conrelid
                           WHERE {user_schema} ORDER BY 1,2,3""",
            "indexes": """SELECT schemaname, tablename, indexname, indexdef FROM pg_indexes
                          WHERE schemaname !~ '^pg_' AND schemaname <> 'information_schema'
                          ORDER BY 1,2,3""",
            "triggers": f"""SELECT n.nspname, t.relname, x.tgname, pg_get_triggerdef(x.oid)
                          FROM pg_trigger x JOIN pg_class t ON t.oid = x.tgrelid
                          JOIN pg_namespace n ON n.oid = t.relnamespace
                          WHERE {user_schema} AND NOT x.tgisinternal ORDER BY 1,2,3""",
        }
        for label, query in metadata.items():
            if self.sql(query) != self.sql(query, "restored"):
                raise RuntimeError(f"restored {label} differ from original")
        inventory = f"""SELECT coalesce(json_agg(json_build_array(c.relkind,
                     format('%I.%I', n.nspname, c.relname)) ORDER BY n.nspname, c.relname), '[]')
                     FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
                     WHERE {user_schema} AND c.relkind IN ('r','S','p')"""
        original = json.loads(self.sql(inventory))
        if original != json.loads(self.sql(inventory, "restored")):
            raise RuntimeError("restored relation inventory differs from original")
        # Relation names have already been quoted by PostgreSQL via %I. Avoid
        # interpolating row contents or logging query results on failure.
        for kind, name in original:
            if kind == "S":
                query = f"SELECT last_value, is_called FROM {name}"
            else:
                query = f'SELECT to_jsonb(r)::text COLLATE "C" FROM ONLY {name} r ORDER BY 1'
            if self.sql(query) != self.sql(query, "restored"):
                raise RuntimeError(f"restored data differs for {name}")
        return len(original)

    def restored_env(self):
        return {**self.env, "PGDATABASE": "restored",
                "GROOT_TEST_POSTGRES": self.env["GROOT_TEST_RESTORED"]}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bindir", help="Directory with PostgreSQL server and backup tools")
    parser.add_argument("--restore", action="store_true", help="Capture the database, restore it and compare schemas and rows")
    parser.add_argument("--after-restore", metavar="COMMAND",
                        help="Run a quoted command on the restored database (implies --restore)")
    parser.add_argument("command", nargs=argparse.REMAINDER, help="Test suite command after --")
    args = parser.parse_args()
    after = shlex.split(args.after_restore) if args.after_restore is not None else None
    if after == []:
        parser.error("provide a nonempty --after-restore command")
    cmd = args.command[1:] if args.command[:1] == ["--"] else args.command
    default = shutil.which("initdb")
    if not args.bindir and not default:
        parser.error("install PostgreSQL server tools or supply --bindir")
    with TemporaryDirectory(prefix="grpg-", dir="/tmp") as work:
        with Postgres(Path(work), args.bindir or Path(default).parent) as server:
            print(f"Temporary PostgreSQL {server.sql('SHOW server_version')} ready on a private socket", flush=True)
            if cmd:
                subprocess.run(cmd, env=server.env, check=True)
            if args.restore or after:
                server.backup_and_restore()
                count = server.compare_restore()
                print(f"Restored schema, rows and sequence state match ({count} relations)", flush=True)
                if after:
                    subprocess.run(after, env=server.restored_env(), check=True)


if __name__ == "__main__":
    try:
        main()
    except subprocess.CalledProcessError as exc:
        sys.exit(exc.returncode)
