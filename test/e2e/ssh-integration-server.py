#!/usr/bin/env python3
"""Compatibility wrapper for the shared Docker fixture manager in test/fixtures/docker_fixtures.py."""

from pathlib import Path
import sys

_FIXTURES_DIR = str(Path(__file__).resolve().parents[1] / "fixtures")
if _FIXTURES_DIR not in sys.path:
    sys.path.insert(0, _FIXTURES_DIR)

import docker_fixtures


if __name__ == "__main__":
    raise SystemExit(docker_fixtures.legacy_server_main())
