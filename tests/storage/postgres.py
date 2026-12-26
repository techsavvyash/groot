"""Run a contract suite on a disposable, private PostgreSQL instance.

No shared connection strings, TCP listener, or existing databases are used.
The server, socket and backups belong to one temporary directory.
"""
import argparse
import os
from pathlib import Path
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


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bindir", help="Directory with PostgreSQL server and backup tools")
    parser.add_argument("--restore", action="store_true", help="Capture the database, restore it and compare schemas")
    parser.add_argument("command", nargs=argparse.REMAINDER, help="Test suite command after --")
    args = parser.parse_args()
    cmd = args.command[1:] if args.command[:1] == ["--"] else args.command
    default = shutil.which("initdb")
    if not args.bindir and not default:
        parser.error("install PostgreSQL server tools or supply --bindir")
    with TemporaryDirectory(prefix="grpg-", dir="/tmp") as work:
        with Postgres(Path(work), args.bindir or Path(default).parent) as server:
            print(f"Temporary PostgreSQL {server.sql('SHOW server_version')} ready on a private socket", flush=True)
            if cmd:
                subprocess.run(cmd, env=server.env, check=True)
            if args.restore:
                server.backup_and_restore()
                schema = """SELECT table_schema, table_name, column_name, data_type, is_nullable
                FROM information_schema.columns
                WHERE table_schema NOT IN ('pg_catalog','information_schema')
                ORDER BY table_schema, table_name, ordinal_position"""
                if server.sql(schema) != server.sql(schema, "restored"):
                    raise RuntimeError("restored schema differs from original")
                print("Restored database column shapes match the source")


if __name__ == "__main__":
    try:
        main()
    except subprocess.CalledProcessError as exc:
        sys.exit(exc.returncode)
