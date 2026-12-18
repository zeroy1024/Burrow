"""Check the latest recording for each disposable fixture. Return counts only."""
import gzip
import json
from pathlib import Path
from django.conf import settings
import os
import re

from orgs.utils import tmp_to_root_org
from terminal.models import Session, Command
from users.models import User

assert re.fullmatch(r"burrow-jms-[0-9a-f]{12}", os.environ["BURROW_EPHEMERAL_SITE"])
report = {}
with tmp_to_root_org():
    user = User.objects.get(username="fixture-browser")
    for protocol in ("ssh", "rdp", "vnc"):
        latest = Session.objects.filter(
            user_id=user.id, protocol=protocol, asset__startswith="burrow-" + protocol + "(",
        ).order_by("-date_start").first()
        if not latest or not latest.is_success or not latest.is_finished or not latest.has_replay:
            continue
        directory = Path(settings.MEDIA_ROOT) / "replay" / latest.get_replay_dir_relative_path()
        if protocol == "ssh":
            path = directory.with_suffix(".cast.gz")
            if not path.is_file() or not Command.objects.filter(
                session=str(latest.id), input__contains="terminal-ok"
            ).exists():
                continue
            with gzip.open(path) as source:
                assert b"terminal-ok" in source.read(2**20)
        else:
            if not list(directory.glob("*.replay.json")):
                continue
            parts = sorted(directory.glob("*.part.gz"))
            if not parts:
                continue
            with gzip.open(parts[0]) as source:
                instructions = source.read(8 << 20)
            assert b".sync," in instructions and b".size," in instructions
        report[protocol] = latest.replay_size
print("BURROW_RESULT=" + json.dumps(report))
