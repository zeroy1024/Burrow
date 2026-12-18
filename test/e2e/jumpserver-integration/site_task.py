"""Exercise the session task handler against one synthetic site and asset."""
import json
import os
import re

from orgs.utils import tmp_to_root_org
from terminal.api.session.task import create_sessions_tasks
from terminal.const import TaskNameType
from terminal.models import Session
from users.models import User


def task():
    assert re.fullmatch(r"burrow-jms-[0-9a-f]{12}", os.environ["BURROW_EPHEMERAL_SITE"])
    protocol = os.environ["TEST_PROTOCOL"]
    operation = os.environ["TEST_CONTROL"]
    assert protocol in ("ssh", "rdp", "vnc")
    assert operation in ("lock_session", "unlock_session", "kill_session")
    with tmp_to_root_org():
        user = User.objects.get(username="fixture-browser")
        session = Session.objects.get(
            user_id=user.id, protocol=protocol, is_finished=False,
            asset__startswith="burrow-" + protocol + "(",
        )
        assert session.terminal.name == "burrow-fixture"
        return len(create_sessions_tasks([str(session.id)], "test-controller", TaskNameType(operation)))


print("BURROW_RESULT=" + json.dumps(task()))
