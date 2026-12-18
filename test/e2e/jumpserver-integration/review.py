"""Act as the assigned reviewer of this fixture's one SSH connection only."""
import os
import re
import time

from orgs.utils import tmp_to_root_org
from tickets.models import Ticket
from users.models import User

assert re.fullmatch(r"burrow-jms-[0-9a-f]{12}", os.environ["BURROW_EPHEMERAL_SITE"])
decision = os.environ["TEST_REVIEW"]
assert decision in ("approve", "reject", "cancel", "closed")
with tmp_to_root_org():
    applicant = User.objects.get(username="fixture-browser")
    reviewer = User.objects.get(username="fixture-reviewer")
    expected = "cancel" if decision == "closed" else decision
    query = Ticket.objects.filter(
        applicant=applicant, type="login_asset_confirm", comment="Burrow test " + expected,
    )
    if decision == "closed":
        assert query.exists() and not query.filter(status="open").exists()
    else:
        for _ in range(60):
            ticket = query.filter(status="open").first()
            if ticket:
                break
            time.sleep(0.1)
        assert ticket and ticket.has_current_assignee(reviewer)
        assert ticket.meta["login_asset_connections"][0]["asset_name"] == "burrow-ssh"
        if decision == "approve":
            ticket.approve(reviewer)
        elif decision == "reject":
            ticket.reject(reviewer)
print("BURROW_RESULT=1")
