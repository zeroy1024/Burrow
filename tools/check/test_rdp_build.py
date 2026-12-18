import hashlib
import json
import os
from pathlib import Path
import struct
import sys
import tarfile
import tempfile
import unittest
from unittest.mock import patch
import zipfile

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "build"))
import rdp


class RDPRuntimeTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.runtime = self.root / "resources/windows-arm64"
        self.runtime.mkdir(parents=True)
        self.binary, self.info, self.notices = (self.runtime / name for name in rdp.artifacts("windows"))
        header = bytearray(128)
        header[:2] = b"MZ"
        struct.pack_into("<I", header, 60, len(header))
        self.binary.write_bytes(header + b"PE\0\0" + struct.pack("<H", 0xaa64))
        self.notices.write_bytes(b"test notices")
        self.manifest = {
            "target": "aarch64-pc-windows-msvc", "abi": rdp.ABI, "packages": [{"name": "fixture"}],
            "sourceSHA256": rdp.source_hash(),
            "buildSHA256": hashlib.sha256(self.binary.read_bytes()).hexdigest(),
            "licensesSHA256": hashlib.sha256(self.notices.read_bytes()).hexdigest(),
        }
        self.info.write_text(json.dumps(self.manifest))

    def test_foreign_build_requires_matching_native_artifacts(self):
        host = b'{"GOHOSTOS":"linux","GOHOSTARCH":"amd64"}'
        with patch.object(rdp.subprocess, "check_output", return_value=host), \
                patch.object(rdp.platform, "system", return_value="Linux"), \
                patch.object(rdp.subprocess, "run") as run:
            rdp.build_rdp("windows", "arm64", self.runtime)
            run.assert_not_called()
            with self.assertRaisesRegex(RuntimeError, "Invalid RDP library"):
                rdp.build_rdp("windows", "amd64", self.runtime)
            for key in ("target", "abi", "packages", "sourceSHA256", "buildSHA256", "licensesSHA256"):
                self.info.write_text(json.dumps({**self.manifest, key: None}))
                with self.subTest(key=key), self.assertRaises(RuntimeError):
                    rdp.build_rdp("windows", "arm64", self.runtime)
            self.info.write_text(json.dumps(self.manifest))
            self.binary.rename(self.runtime / "wrong.dll")
            with self.assertRaises(FileNotFoundError):
                rdp.build_rdp("windows", "arm64", self.runtime)

    def test_native_cache_requires_unchanged_sources_and_outputs(self):
        host = b'{"GOHOSTOS":"windows","GOHOSTARCH":"amd64"}'
        cache = self.root / "cache"
        compiled = cache / "target" / self.manifest["target"] / "release" / self.binary.name
        compiled.parent.mkdir(parents=True)
        compiled.write_bytes(self.binary.read_bytes())
        with patch.object(rdp, "CACHE", cache), \
                patch.object(rdp, "metadata", return_value=(self.manifest, self.notices.read_bytes())), \
                patch.object(rdp.subprocess, "check_output", return_value=host), \
                patch.object(rdp.platform, "system", return_value="Linux"), \
                patch.object(rdp.subprocess, "run") as run:
            def build():
                rdp.build_rdp("windows", "arm64", self.runtime)

            build()
            build()
            run.assert_called_once()
            for path in (self.binary, self.info, self.notices):
                run.reset_mock()
                expected = path.read_bytes()
                path.write_bytes(b"corrupt")
                build()
                build()
                run.assert_called_once()
                self.assertEqual(path.read_bytes(), expected)
            run.reset_mock()
            with patch.object(rdp, "source_hash", return_value="new sources"):
                self.manifest["sourceSHA256"] = "new sources"
                build()
                build()
                run.assert_called_once()
            with self.assertRaisesRegex(RuntimeError, "sources changed"):
                build()

    def test_update_and_portable_archives_preserve_native_resources(self):
        for fmt in ("zip", "tar.gz"):
            file = self.root / ("burrow." + fmt)
            if fmt == "zip":
                with zipfile.ZipFile(file, "w") as archive:
                    for p in self.runtime.iterdir():
                        archive.write(p, "Burrow/" + p.name)
            else:
                with tarfile.open(file, "w:gz") as archive:
                    for p in self.runtime.iterdir():
                        archive.add(p, "Burrow/" + p.name)
            rdp.check_archive(file, "windows", self.runtime, "Burrow")
            with self.assertRaises(KeyError):
                rdp.check_archive(file, "windows", self.runtime)
            contents = self.binary.read_bytes()
            self.binary.write_bytes(contents + b"different build")
            with self.assertRaisesRegex(RuntimeError, "differs"):
                rdp.check_archive(file, "windows", self.runtime, "Burrow")
            self.binary.write_bytes(contents)

    def test_metadata_is_portable_and_includes_sibling_notices(self):
        for name in ("base", "child"):
            (self.root / name).mkdir()
        (self.root / "base/LICENSE-MIT").write_text("fixture-license-body")
        packages = [
            dict(name=name, version="1", license="MIT", source="registry", repository="https://example.invalid",
                 manifest_path=str(self.root / name / "Cargo.toml"))
            for name in ("child", "base")
        ]
        with patch.object(rdp.subprocess, "check_output", return_value=json.dumps({"packages": packages})):
            info, notices = rdp.metadata("aarch64-apple-darwin", os.environ.copy())
        self.assertEqual([entry["name"] for entry in info["packages"]], ["base", "child", "OpenSSL"])
        self.assertNotIn(str(self.root), json.dumps(info))
        self.assertIn(b"child 1 (MIT) [1]", notices)
        self.assertEqual(notices.count(b"fixture-license-body"), 1)
        packages[0]["repository"] = None
        with patch.object(rdp.subprocess, "check_output", return_value=json.dumps({"packages": packages})):
            with self.assertRaisesRegex(RuntimeError, "Missing RDP license"):
                rdp.metadata("aarch64-apple-darwin", os.environ.copy())
