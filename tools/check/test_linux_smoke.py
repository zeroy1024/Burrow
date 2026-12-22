import importlib.util
from pathlib import Path
import shutil
import struct
import subprocess
import tempfile
import unittest

import linux_smoke


def write_elf(path, arch, *, executable=False):
    header = bytearray(64)
    header[:6] = b"\x7fELF\x02\x01"
    struct.pack_into("<HH", header, 16, 2 if executable else 3, {"amd64": 62, "arm64": 183}[arch])
    path.write_bytes(header)


class LinuxSmokeHelpersTests(unittest.TestCase):
    def test_parse_ldd_missing_reports_only_missing_entries(self):
        sample = "\n".join([
            "\tlinux-vdso.so.1 (0x00007fff)",
            "\tlibgtk-3.so.0 => /lib/x86_64-linux-gnu/libgtk-3.so.0 (0x00007f00)",
            "\tlibmissing.so.1 => not found",
        ])
        self.assertEqual(linux_smoke.parse_ldd_missing(sample), ["libmissing.so.1 => not found"])
        self.assertEqual(linux_smoke.parse_ldd_missing("\tlibc.so.6 => /lib/libc.so.6\n"), [])

    def test_check_deb_depends_rejects_webkit_and_requires_gtk3(self):
        linux_smoke.check_deb_depends("libgtk-3-0, libc6 (>= 2.34)")
        with self.assertRaisesRegex(RuntimeError, "WebKitGTK"):
            linux_smoke.check_deb_depends("libgtk-3-0, libwebkit2gtk-4.1-0")
        with self.assertRaisesRegex(RuntimeError, "GTK 3"):
            linux_smoke.check_deb_depends("libc6 (>= 2.34)")

    def test_has_mapped_burrow_window_checks_title_and_dimensions(self):
        tree = '  0x400003 "Burrow": ("burrow" "burrow")  1180x760+50+20  +50+20\n'
        self.assertTrue(linux_smoke.has_mapped_burrow_window(tree))
        self.assertFalse(linux_smoke.has_mapped_burrow_window('  0x400003 "Burrow": ("burrow" "burrow")  1x1+0+0\n'))
        self.assertFalse(linux_smoke.has_mapped_burrow_window('  0x400003 "Other": ("other" "other")  1280x800+0+0\n'))

    def test_verify_directory_layout_validates_binaries_and_excludes_metadata(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            write_elf(root / "burrow", "arm64", executable=True)
            for name in linux_smoke.LINUX_SYMBOLS:
                write_elf(root / name, "arm64")
            linux_smoke.verify_directory_layout(root, "arm64")

            with self.assertRaisesRegex(RuntimeError, "Invalid"):
                linux_smoke.verify_directory_layout(root, "amd64")

            (root / "rdp-dependencies.json").write_text("{}", encoding="utf-8")
            with self.assertRaisesRegex(RuntimeError, "Build metadata"):
                linux_smoke.verify_directory_layout(root, "arm64")

    def test_linux_docker_pipeline_script_is_valid_bash(self):
        script_path = Path(__file__).resolve().parents[1] / "build" / "linux-docker.py"
        spec = importlib.util.spec_from_file_location("linux_docker", script_path)
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)

        pipeline = module.build_pipeline_script(
            "amd64", native=True, test=True, race=True, package=True, smoke=True
        )
        self.assertIn('(cd core && BURROW_RDP_LIB="/work/desktop/resources/linux-amd64/burrow_rdp.so"', pipeline)
        bash = shutil.which("bash")
        if bash:
            result = subprocess.run([bash, "-n"], input=pipeline, text=True, capture_output=True)
            self.assertEqual(result.returncode, 0, result.stderr)


if __name__ == "__main__":
    unittest.main()
