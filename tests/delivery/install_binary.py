#!/usr/bin/env python3
"""Exercise the release installer without touching a real installation."""
import hashlib
import os
import re
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = (ROOT / "scripts/install-binary.sh").read_text()
PAYLOAD = b"#!/bin/sh\nprintf 'test binary\\n'\n"
HASH = hashlib.sha256(PAYLOAD).hexdigest()


class InstallerTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory(prefix="groot installer test ")
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.bin = self.root / "bin"
        self.bin.mkdir()
        self.tools = self.root / "tools"
        self.tools.mkdir()
        (self.root / "payload").write_bytes(PAYLOAD)
        for name, content in {
            "uname": '#!/bin/sh\ncase "$1" in -s) echo "$TEST_SYSTEM";; -m) echo "$TEST_ARCH";; esac\n',
            "curl": ('#!/bin/sh\nwhile [ "$#" -gt 1 ]; do\n'
                     'case "$1" in https://*) printf "%s" "$1" > "$HOME/download";;\n'
                     '-o) cp "$TEST_PAYLOAD" "$2"; exit $?;; esac\nshift\ndone\nexit 1\n'),
        }.items():
            path = self.tools / name
            path.write_text(content)
            path.chmod(0o755)
        self.script = self.root / "install.sh"
        self.script.write_text(re.sub(r"(platform=[a-z0-9-]+; expected=)'[^']+'", rf"\g<1>'{HASH}'", SCRIPT))
        self.env = dict(os.environ, HOME=str(self.root), GROOT_INSTALL_DIR=str(self.bin),
                        TEST_SYSTEM="Linux", TEST_ARCH="x86_64",
                        TEST_PAYLOAD=str(self.root / "payload"), PATH=f"{self.tools}:/usr/bin:/bin")

    def run_installer(self):
        return subprocess.run(["sh", str(self.script)], env=self.env, text=True, capture_output=True)

    def test_release_asset_selection(self):
        version = re.search(r"^version=(v[0-9.]+)$", SCRIPT, re.MULTILINE).group(1)
        url = self.root / "download"
        for system, arch, platform in [
            ("Darwin", "arm64", "darwin-arm64"), ("Darwin", "x86_64", "darwin-amd64"),
            ("Linux", "aarch64", "linux-arm64"), ("Linux", "x86_64", "linux-amd64"),
        ]:
            with self.subTest(platform=platform):
                self.env.update(TEST_SYSTEM=system, TEST_ARCH=arch)
                self.assertEqual(self.run_installer().returncode, 0)
                self.assertEqual(url.read_text(), "https://github.com/techsavvyash/groot/releases/"
                                 f"download/{version}/groot-{platform}")
                url.unlink()
        self.env["TEST_ARCH"] = "unknown"
        self.assertNotEqual(self.run_installer().returncode, 0)
        self.assertFalse(url.exists())

    def test_default_location_and_path_hint(self):
        del self.env["GROOT_INSTALL_DIR"]
        result = self.run_installer()
        self.assertEqual(result.returncode, 0)
        self.assertIn('export PATH="$HOME/.local/bin:$PATH"', result.stdout)
        self.assertEqual((self.root / ".local/bin/groot").read_bytes(), PAYLOAD)
        on_path = self.root / "go/bin"
        on_path.mkdir(parents=True)
        self.env["PATH"] = f"{on_path}:{self.env['PATH']}"
        self.assertNotIn("export PATH", self.run_installer().stdout)
        self.assertEqual((on_path / "groot").read_bytes(), PAYLOAD)

    def test_install_repeat_and_modified_file(self):
        self.assertEqual(self.run_installer().returncode, 0)
        self.assertEqual((self.bin / "groot").read_bytes(), PAYLOAD)
        self.assertIn("PATH", self.run_installer().stdout)
        (self.bin / "groot").write_text("edited")
        self.assertNotEqual(self.run_installer().returncode, 0)
        self.assertEqual((self.bin / "groot").read_text(), "edited")

    def test_checksum_and_unrelated_targets(self):
        (self.root / "payload").write_text("wrong")
        self.assertNotEqual(self.run_installer().returncode, 0)
        self.assertFalse((self.bin / "groot").exists())
        (self.bin / "groot").symlink_to(self.root / "missing")
        self.assertNotEqual(self.run_installer().returncode, 0)
        self.assertTrue((self.bin / "groot").is_symlink())

    def test_partial_stream_and_existing_binary_on_bad_download(self):
        truncated = self.script.read_text().rsplit('main "$@"', 1)[0]
        result = subprocess.run(["sh"], input=truncated, env=self.env, text=True, capture_output=True)
        self.assertEqual(result.returncode, 0)
        self.assertFalse((self.bin / "groot").exists())
        self.assertEqual(self.run_installer().returncode, 0)
        (self.root / "payload").write_text("bad download")
        self.assertNotEqual(self.run_installer().returncode, 0)
        self.assertEqual((self.bin / "groot").read_bytes(), PAYLOAD)
        self.assertEqual((self.bin / ".groot-binary.sha256").read_text().strip(), HASH)

    def test_unrelated_file_and_symlinked_target_directory(self):
        binary = self.bin / "groot"
        binary.write_text("unrelated")
        self.assertNotEqual(self.run_installer().returncode, 0)
        self.assertEqual(binary.read_text(), "unrelated")
        binary.unlink()
        alias = self.root / "bin alias"
        alias.symlink_to(self.bin, target_is_directory=True)
        self.env["GROOT_INSTALL_DIR"] = str(alias)
        self.assertEqual(self.run_installer().returncode, 0)
        self.assertEqual(binary.read_bytes(), PAYLOAD)

    def test_original_standalone_adoption(self):
        # Stub only the historical binary's digest; downloaded bytes are hashed normally.
        original = self.bin / "groot"
        original.write_text("historical test asset")
        sha = self.tools / "sha256sum"
        sha.write_text('#!/bin/sh\nif [ "$1" = "$TEST_OLD_BINARY" ]; then\n'
                       '  printf "%s  %s\\n" "$TEST_OLD_HASH" "$1"\n'
                       'else PATH=/usr/bin:/bin; if command -v sha256sum >/dev/null; then '
                       'exec sha256sum "$@"; else exec shasum -a 256 "$@"; fi; fi\n')
        sha.chmod(0o755)
        self.env.update(TEST_OLD_BINARY=str(original.resolve()), TEST_OLD_HASH=(
            "aae6a9e2456256e8b9e1ef217b65ecdd64d36346a3821298ce7380b2fab565a2"))
        self.assertEqual(self.run_installer().returncode, 0)
        self.assertEqual(original.read_bytes(), PAYLOAD)
        self.assertEqual((self.bin / ".groot-binary.sha256").read_text().strip(), HASH)
        # A receipt forbids re-adoption, even if the supplied digest is historical.
        original.write_text("edited")
        self.assertNotEqual(self.run_installer().returncode, 0)
        self.assertEqual(original.read_text(), "edited")
        (self.bin / ".groot-binary.sha256").unlink()
        self.env["TEST_OLD_HASH"] = "0" * 64
        self.assertNotEqual(self.run_installer().returncode, 0)
        self.assertEqual(original.read_text(), "edited")

    def test_source_install_upgrade_and_lock(self):
        marker = self.root / "lib/groot/INSTALLATION"
        marker.parent.mkdir(parents=True)
        marker.write_text("Groot toolkit installation v1\n")
        (self.bin / "groot").write_text("old")
        self.assertEqual(self.run_installer().returncode, 0)
        (self.bin / ".groot-install-lock").mkdir()
        result = self.run_installer()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Another installer", result.stderr)
        self.assertEqual((self.bin / "groot").read_bytes(), PAYLOAD)

    def test_target_storage_failure_is_not_reported_as_concurrency(self):
        mkdir = self.tools / "mkdir"
        mkdir.write_text('#!/bin/sh\ncase "$1" in */.groot-install-lock) '
                         'echo "No space left on device" >&2; exit 1;; esac\nexec /bin/mkdir "$@"\n')
        mkdir.chmod(0o755)
        result = self.run_installer()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("No space left on device", result.stderr)
        self.assertNotIn("Another installer", result.stderr)
        self.assertFalse((self.root / "download").exists())

    def test_noexec_target_leaves_existing_installation_intact(self):
        self.assertEqual(self.run_installer().returncode, 0)
        chmod = self.tools / "chmod"
        chmod.write_text("#!/bin/sh\nexit 0\n")
        chmod.chmod(0o755)
        result = self.run_installer()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("GROOT_INSTALL_DIR", result.stderr)
        self.assertEqual((self.bin / "groot").read_bytes(), PAYLOAD)
        self.assertFalse((self.bin / ".groot-install-lock").exists())


if __name__ == "__main__":
    unittest.main()
