"""Black-box tests for IR queries. Run after npm ci, from a Git checkout."""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import unittest
from tempfile import TemporaryDirectory


ROOT = Path(__file__).resolve().parents[2]
CANARY = "GROOT_PRIVATE_QUERY_PROBE_4837"
OPERATION = "operation:shop/pay"
MODULE = """import { Groot } from "@groot/typescript-runtime"
import { Journal } from "./ports/outbound/journal.js"
import { Store } from "./store.js"
export const Shop = Groot.module({
  name: "shop", services: Groot.services(Groot.provide(Store).as(Journal))
})
throw new Error("inspection ran application code")
"""
SETTINGS = """import { Config } from "@groot/typescript-runtime"
export const Settings = Config.group("shop", {
  max: Config.integer("max", { required: true }),
  token: Config.secret("token")
})
"""


def app(root, name):
    directory = root / name
    module = directory / "src/modules/shop"
    module.mkdir(parents=True)
    (directory / "groot.yaml").write_text(f"version: 1\nname: {name}\nlanguage: typescript\n")
    (module / "module.ts").write_text(MODULE)
    (module / "config.ts").write_text(SETTINGS)
    (directory / "src/index.ts").write_text("""
const unrelated = { operations: [{
  feature: "shop", name: "ghost", http: true && false, mcp: true, execute: () => ""
}] }
""")
    (directory / "config").mkdir()
    (directory / "config/default.yaml").write_text("token: [" + CANARY)
    return directory


def model():
    return {
        "version": 2,
        "operations": [{"id": OPERATION, "moduleId": "module:shop", "kind": "command",
                        "portIds": [], "inputTypeId": "type:shop/Request", "timeoutMs": 300}],
        "types": [
            {"id": "type:shop/Request", "moduleId": "module:shop", "space": "wire",
             "kind": "record", "fields": [{"name": "currency", "typeId": "type:shop/Text",
                                           "optional": False, "nullable": False,
                                           "constraints": {"minLength": 3}}]},
            {"id": "type:shop/Text", "moduleId": "module:shop", "space": "wire",
             "kind": "scalar", "representation": "string"},
        ],
    }


def author(directory, data):
    (directory / "src/modules/shop/groot.model.yaml").write_text(json.dumps(data))


class QueryTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        temp = TemporaryDirectory(prefix="groot queries ")
        cls.addClassCleanup(temp.cleanup)
        cls.cli = Path(temp.name) / "groot"
        subprocess.run(["go", "build", "-o", cls.cli, "./cmd/groot"], cwd=ROOT, check=True)

    def setUp(self):
        temp = TemporaryDirectory(prefix="groot workspace ")
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.app = app(self.root, "shop")
        author(self.app, model())

    def run_cli(self, *args, fail=False):
        env = {k: v for k, v in os.environ.items() if not k.startswith(("GROOT_", "GIT_"))}
        env.update(GROOT_FRAMEWORK=str(ROOT), GROOT_SHOP__TOKEN=CANARY)
        result = subprocess.run(
            [self.cli, *args, "--json"], cwd=self.root if args[0] == "workspace" or "--workspace" in args else self.app,
            env=env, capture_output=True, text=True, timeout=45,
        )
        self.assertFalse(CANARY in result.stdout + result.stderr, "configuration disclosed")
        self.assertEqual(result.returncode != 0, fail, (args, result.stderr[:400]))
        if result.stdout:
            return json.loads(result.stdout)

    def snapshot(self):
        return self.run_cli("inspect", "--full")

    def diff(self, snapshot, fail=False):
        (self.app / "baseline.json").write_text(json.dumps(snapshot))
        return self.run_cli("diff", "--base", "baseline.json", "--fail-on", "breaking", fail=fail)

    def test_round_trip_and_source_locations(self):
        doc = self.snapshot()
        self.assertEqual(doc["routes"] + doc["tools"], [])
        doc["operations"][0]["source"]["line"] += 10
        self.assertEqual(self.diff(doc)["changes"], [])
        self.assertEqual(self.run_cli("inspect", "service", OPERATION)["id"], OPERATION)
        self.assertIn(OPERATION, self.run_cli("impact", "type:shop/Text")["dependents"])
        self.assertIn("type:shop/Request", self.run_cli("context", OPERATION)["items"])
        graph = self.run_cli("graph")
        self.assertFalse(any(edge["from"] == edge["to"] for edge in graph["edges"]))

    def test_git_snapshot_without_checkout(self):
        def git(*args):
            env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
            subprocess.run(["git", "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgSign=false",
                            "-c", "user.name=Groot test", "-c", "user.email=ci@example.invalid",
                            *args], cwd=self.app, env=env, check=True, capture_output=True)
        git("init", "-q")
        snapshot = self.app / "baseline.json"
        snapshot.write_bytes((ROOT / "tests/model/typescript.json").read_bytes())
        git("add", "baseline.json")
        git("commit", "-qm", "Test contract snapshot")
        snapshot.write_text("uncommitted changes")
        changes = self.run_cli("diff", "--base", "HEAD:baseline.json")
        self.assertEqual(snapshot.read_text(), "uncommitted changes")
        self.assertTrue(changes["breaking"])
        self.assertTrue(any(c["id"] == "operation:payments/charge" for c in changes["changes"]))

    def test_reject_trailing_baseline(self):
        (self.app / "broken.json").write_text(json.dumps(self.snapshot()) + "\n{}\n")
        self.run_cli("diff", "--base", "broken.json", fail=True)

    def test_analysis_coverage_regression(self):
        before = self.snapshot()
        before["incomplete"].remove("storage")
        self.assertIn({"section": "analysis", "id": "storage", "change": "section became incomplete",
                       "breaking": True}, self.diff(before, fail=True)["changes"])

    def test_section_specific_ids(self):
        self.run_cli("graph", "workflow", OPERATION, fail=True)
        self.run_cli("impact", "port", OPERATION, fail=True)
        self.run_cli("storage", "check", OPERATION, fail=True)
        self.run_cli("storage", "check", fail=True)
        self.assertIn("type:shop/Text", self.run_cli("context", "type:shop/Text")["items"])

    def test_diff_required_key_loses_default(self):
        before = self.snapshot()
        before["configuration"][0]["default"] = 10
        self.assertTrue(self.diff(before, fail=True)["breaking"])

    def test_conditional_required_and_new_selector_default_are_breaking(self):
        config = self.app / "src/modules/shop/config.ts"
        config.write_text("""import { Config } from "@groot/typescript-runtime"
export const Settings = Config.group("shop", {
  driver: Config.provider("driver", { values: ["memory", "postgres"], default: "memory" }),
  dsn: Config.secret("dsn", { required: true, when: { key: "shop.driver", equals: "postgres" } })
})
""")
        before = self.snapshot()
        text = config.read_text()
        config.write_text(text.replace(', when: { key: "shop.driver", equals: "postgres" }', ''))
        changes = self.diff(before, fail=True)["changes"]
        self.assertTrue(any(c["id"] == "config:shop.dsn" and c["breaking"] for c in changes))
        config.write_text(text.replace('default: "memory"', 'default: "postgres"'))
        changes = self.diff(before, fail=True)["changes"]
        self.assertTrue(any(c["id"] == "config:shop.dsn" and c["breaking"] for c in changes))

    def test_diff_reports_event_and_link_withdrawal(self):
        current = model()
        current["events"] = [{"id": "event:shop/authorized", "moduleId": "module:shop",
                              "name": "shop.authorized", "channel": "receipts",
                              "version": "2.0.0", "payloadTypeId": "type:shop/Request"}]
        current["links"] = [{"id": "link:shop/charge", "fromId": OPERATION, "toService": "checkout",
                             "toId": "event:shop/authorized", "transport": "queue", "queue": "receipts"}]
        author(self.app, current)
        before = self.snapshot()
        current["events"][0]["channel"] = "payments"
        del current["links"]
        author(self.app, current)
        changes = self.diff(before, fail=True)["changes"]
        self.assertTrue(any(c["section"] == "events" and c["breaking"] for c in changes))
        self.assertTrue(any(c["section"] == "links" and c["breaking"] for c in changes))

    def test_diff_tighter_field_constraint(self):
        before = self.snapshot()
        before["types"][0]["fields"][0]["constraints"]["minLength"] = 1
        self.assertTrue(self.diff(before, fail=True)["breaking"])

    def test_link_acceptance_is_an_unordered_set_of_typed_values(self):
        current = model()
        accepted = ["1", 1, True, False, "paid"]
        current["links"] = [{"id": "link:shop/charge", "fromId": OPERATION, "toService": "checkout",
                             "toId": "operation:checkout/charge", "transport": "http", "accepts": accepted}]
        author(self.app, current)
        before = self.snapshot()
        accepted.reverse()
        author(self.app, current)
        self.assertEqual(self.diff(before), {"breaking": False, "changes": []})
        accepted.pop()  # The string "1" and integer 1 are distinct.
        author(self.app, current)
        diff = self.diff(before, fail=True)
        self.assertTrue(diff["breaking"])
        self.assertTrue(any(c["section"] == "links" and c["change"] == "changed accepts"
                            and c["breaking"] for c in diff["changes"]))

    def test_workspace_uses_service_qualified_targets(self):
        other = app(self.root, "checkout")
        remote = model()
        target = "event:shop/authorized"
        remote["events"] = [{"id": target, "moduleId": "module:shop", "name": "shop.authorized",
                             "version": "2.0.0", "payloadTypeId": "type:shop/Request", "channel": "receipts"}]
        author(other, remote)
        (self.root / "groot.work.yaml").write_text("version: 1\nservices: [shop, checkout]\n")
        current = model()
        current["links"] = [{"id": "link:shop/charge", "fromId": OPERATION, "toService": "checkout",
                             "toId": target, "transport": "queue", "queue": "receipts", "contractVersion": "2.0.0"}]
        author(self.app, current)
        graph = self.run_cli("workspace", "graph")
        self.assertIn({"from": "shop/link:shop/charge", "to": "checkout/" + target,
                       "kind": "queue"}, graph["edges"])
        self.assertEqual(self.run_cli("workspace", "impact", "checkout")["dependents"], ["shop"])
        impact = self.run_cli("workspace", "impact", "checkout/type:shop/Request")
        for dependent in ("checkout/" + target, "shop/link:shop/charge", "shop/" + OPERATION):
            self.assertIn(dependent, impact["dependents"])
        self.run_cli("workspace", "impact", "missing/" + target, fail=True)
        current["links"][0]["contractVersion"] = "3.0.0"
        author(self.app, current)
        self.run_cli("workspace", "check", fail=True)
        self.run_cli("workspace", "impact", "checkout/" + target, fail=True)
        current["links"][0]["toId"] = "event:shop/unknown"
        author(self.app, current)
        self.run_cli("workspace", "check", fail=True)

    def test_workspace_baseline_uses_declared_incoming_output_values(self):
        remote_app = app(self.root, "checkout")
        remote = model()
        target = "event:shop/authorized"
        remote["types"][1].update(kind="enum", values=["authorized"])
        remote["events"] = [{"id": target, "moduleId": "module:shop", "name": "shop.authorized",
                             "version": "2.0.0", "payloadTypeId": "type:shop/Request", "channel": "receipts"}]
        author(remote_app, remote)
        local = model()
        local["links"] = [{"id": "link:shop/charge", "fromId": OPERATION, "toService": "checkout",
                           "toId": target, "transport": "queue", "queue": "receipts", "accepts": ["authorized"]}]
        author(self.app, local)
        (self.root / "groot.work.yaml").write_text("version: 1\nservices: [shop, checkout]\n")
        self.run_cli("workspace", "check")
        baseline = self.run_cli("workspace", "inspect")
        (self.root / "before.json").write_text(json.dumps(baseline))
        self.assertEqual(self.run_cli("diff", "--workspace", "--base", "before.json")["changes"], [])
        remote["types"][1]["values"].append("declined")
        author(remote_app, remote)
        self.run_cli("workspace", "check", fail=True)
        diff = self.run_cli("diff", "--workspace", "--base", "before.json", "--fail-on", "breaking", fail=True)
        self.assertTrue(any(c["id"] == "checkout/" + target and c["breaking"] for c in diff["changes"]))
        del local["links"][0]["accepts"]
        author(self.app, local)
        self.run_cli("workspace", "check")

    def test_workspace_rejects_unexposed_or_wrong_kind_of_http_target(self):
        other = app(self.root, "checkout")
        author(other, model())
        (self.root / "groot.work.yaml").write_text("version: 1\nservices: [shop, checkout]\n")
        for target in ("module:shop", OPERATION):
            with self.subTest(target=target):
                current = model()
                current["links"] = [{"id": "link:shop/charge", "fromId": OPERATION, "toService": "checkout",
                                     "toId": target, "transport": "http"}]
                author(self.app, current)
                self.run_cli("workspace", "check", fail=True)

    def test_complete_workflow_requires_closed_transactions(self):
        current = model()
        workflow = {"id": "workflow:shop/pay", "moduleId": "module:shop", "operationId": OPERATION,
                    "complete": True, "steps": [
                        {"id": "step:start", "kind": "begin", "transaction": "pay"},
                        {"id": "step:finish", "kind": "end"},
                    ], "edges": [{"from": "step:start", "to": "step:finish"}]}
        current["workflows"] = [workflow]
        author(self.app, current)
        self.run_cli("inspect", "--full", fail=True)
        workflow["steps"][1] = {"id": "step:finish", "kind": "commit", "transaction": "pay"}
        author(self.app, current)
        self.assertTrue(self.snapshot()["workflows"][0]["complete"])
        del workflow["steps"][1]["transaction"]
        author(self.app, current)
        self.run_cli("inspect", "--full", fail=True)

    def test_storage_checksum_and_atomic_target(self):
        migration = self.app / "schema.sql"
        migration.write_text("CREATE TABLE journal (id bigint);\n")
        current = model()
        current["storage"] = [{
            "id": "storage:shop/journal", "moduleId": "module:shop",
            "portId": "port:shop/outbound/Journal", "guarantees": ["unique"],
            "implementations": [{"providerId": "provider:shop/Store", "engine": "postgres",
                                 "migrations": [{"id": "001", "source": {"file": "schema.sql", "line": 1},
                                                 "destructive": False, "reversible": True,
                                                 "checksum": hashlib.sha256(migration.read_bytes()).hexdigest()}]}]
        }]
        author(self.app, current)
        self.assertTrue(self.run_cli("storage", "check")["valid"])
        self.assertTrue(self.run_cli("storage", "check", "port:shop/outbound/Journal")["valid"])
        self.run_cli("storage", "check", OPERATION, fail=True)
        baseline = self.snapshot()
        current["storage"][0]["implementations"][0]["migrations"][0]["destructive"] = True
        author(self.app, current)
        changes = self.diff(baseline, fail=True)["changes"]
        self.assertTrue(any(item["section"] == "storage" and item["breaking"] and
                            "became destructive" in item["change"] for item in changes), changes)
        current["storage"][0]["implementations"][0]["migrations"][0]["destructive"] = False
        author(self.app, current)
        original = migration.read_bytes()
        migration.write_text("-- changed")
        self.run_cli("storage", "check", fail=True)
        self.run_cli("storage", "check", "port:shop/outbound/Journal", fail=True)
        migration.write_bytes(original)
        current["storage"][0]["atomicWith"] = ["host:http"]
        author(self.app, current)
        self.run_cli("storage", "check", fail=True)

    def test_workflow_requires_committed_transaction(self):
        current = model()
        flow = {"id": "workflow:shop/pay", "moduleId": "module:shop", "operationId": OPERATION,
                "complete": True, "steps": [
                    {"id": "step:start", "kind": "begin", "transaction": "pay"},
                    {"id": "step:pending", "kind": "enqueue", "transaction": "pay"},
                    {"id": "step:finish", "kind": "commit", "transaction": "pay"},
                    {"id": "step:publish", "kind": "publish"},
                ], "edges": [{"from": "step:start", "to": "step:pending"},
                             {"from": "step:pending", "to": "step:finish"},
                             {"from": "step:finish", "to": "step:publish"}]}
        current["workflows"] = [flow]
        author(self.app, current)
        self.assertTrue(self.snapshot()["workflows"][0]["complete"])
        for target, action in [("step:absent", "commit"), ("step:publish", "rollback")]:
            with self.subTest(target=target, action=action):
                flow["steps"][2]["kind"] = action
                flow["edges"][2]["to"] = target
                author(self.app, current)
                self.run_cli("inspect", "--full", fail=True)


if __name__ == "__main__":
    unittest.main()
