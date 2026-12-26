"""Exercise the CLI and the deployed Effect loader independently.

Run with python3 tests/config/test_regressions.py after npm ci.
"""

import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[2]
TOKEN = "GROOT_PROBE_5E21"
IMPORT = 'import { Config } from "@groot/typescript-runtime"\n'
GROUP = """export const Settings = Config.group("payments", {
  amount: Config.integer("amount", { default: 10 }),
  dsn: Config.secret("dsn", { required: true }),
  user: Config.string("user")
})
"""

# Run in a fresh process so warnings sent directly to stderr are observable.
EFFECT = """
import * as Config from "./runtimes/typescript/src/config.ts"
import * as Effect from "effect/Effect"
""" + GROUP + """
try {
  const store = await Effect.runPromise(Config.make(Settings, {
    directory: process.argv[2], env: {}, strict: true
  }))
  console.log(JSON.stringify(await Effect.runPromise(store.service.snapshot)))
} catch (error) {
  console.error(String(error))
  process.exitCode = 1
}
"""


class ConfigRegressions(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        temp = tempfile.TemporaryDirectory(prefix="groot config regression ")
        cls.addClassCleanup(temp.cleanup)
        cls.cli = Path(temp.name) / "groot"
        subprocess.run(["go", "build", "-o", cls.cli, "./cmd/groot"], cwd=ROOT, check=True)

    def setUp(self):
        temp = tempfile.TemporaryDirectory(prefix="groot config app ")
        self.addCleanup(temp.cleanup)
        self.app = Path(temp.name) / "app"
        self.source = self.app / "src/modules/payments/config.ts"
        self.source.parent.mkdir(parents=True)
        self.source.write_text(IMPORT + GROUP)
        (self.app / "groot.yaml").write_text("version: 1\nname: test\nlanguage: typescript\n")
        self.directory = self.app / "config"

    def invoke(self, *args, supply_secret=True):
        env = {k: v for k, v in os.environ.items() if not k.startswith("GROOT_")}
        env.update(GROOT_FRAMEWORK=str(ROOT))
        if supply_secret:
            env.update(GROOT_PAYMENTS__DSN=TOKEN)
        result = subprocess.run(
            [self.cli, "config", *args, "--json"], env=env, cwd=self.app,
            capture_output=True, text=True, timeout=20,
        )
        self.assertFalse(TOKEN in result.stdout + result.stderr, "configuration value disclosed")
        return result

    def test_sync_rejects_directory_symlink(self):
        outside = self.app.parent / "outside"
        outside.mkdir()
        self.directory.symlink_to(outside, target_is_directory=True)
        result = self.invoke("sync")
        self.assertEqual(list(outside.iterdir()), [])
        self.assertNotEqual(result.returncode, 0)

    def test_sync_rejects_unsafe_target_before_first_write(self):
        self.directory.mkdir()
        original = "# keep operator comment\n"
        defaults = self.directory / "default.yaml"
        defaults.write_text(original)
        (self.directory / "schema.json").symlink_to(self.source)
        self.assertNotEqual(self.invoke("sync").returncode, 0)
        self.assertEqual(defaults.read_text(), original)
        self.assertFalse((self.app / ".env.example").exists())

    def test_malformed_declaration_is_not_a_valid_projection(self):
        self.source.write_text(IMPORT + GROUP + "export const broken = ;\n")
        self.assertNotEqual(self.invoke("list").returncode, 0)

    def test_mutable_options_cannot_expose_sensitive_value(self):
        self.source.write_text(IMPORT + """
const options = { sensitive: false }
options.sensitive = true
export const Settings = Config.group("payments", {
  dsn: Config.string("dsn", options)
})
""")
        result = self.invoke("explain", "payments.dsn")
        if result.returncode == 0:
            self.assertTrue(json.loads(result.stdout)["sensitive"])

    def load_yaml(self, yaml):
        (self.directory / "default.yaml").write_text(yaml)
        actual = subprocess.run(
            ["node", "--input-type=module", "-", str(self.directory)],
            cwd=ROOT, input=EFFECT, capture_output=True, text=True, timeout=20,
        )
        self.assertFalse(TOKEN in actual.stdout + actual.stderr, "Effect disclosed input")
        return actual, self.invoke("validate", supply_secret=False)

    def test_valid_yaml_has_the_same_result(self):
        self.directory.mkdir()
        effect, cli = self.load_yaml(f"payments: {{dsn: {TOKEN}, amount: 12}}\n")
        self.assertEqual(effect.returncode, 0, effect.stderr)
        self.assertEqual(json.loads(effect.stdout)["amount"], 12)
        self.assertEqual(cli.returncode, 0, cli.stderr)

    def test_effect_and_cli_reject_ambiguous_or_invalid_yaml(self):
        self.directory.mkdir()
        cases = {
            "custom tag": f"payments:\n  dsn: !secret {TOKEN}\n",
            "sensitive alias": f"payments:\n  dsn: &input {TOKEN}\n  user: *input\n",
            "dotted duplicate": "payments: {dsn: ok, amount: 12}\npayments.amount: 13\n",
            "quoted integer": 'payments: {dsn: ok, amount: "12"}\n',
            "null integer": "payments: {dsn: ok, amount: null}\n",
            "floating point": "payments: {dsn: ok, amount: 1.0}\n",
        }
        for label, yaml in cases.items():
            with self.subTest(label):
                effect, cli = self.load_yaml(yaml)
                self.assertNotEqual(effect.returncode, 0)
                self.assertIn("ConfigError", effect.stderr)
                self.assertNotEqual(cli.returncode, 0)


if __name__ == "__main__":
    unittest.main()
