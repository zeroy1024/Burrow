"""Revoke the one synthetic authorization, keeping the user signed in."""
import os
import re

from orgs.models import Organization
from orgs.utils import tmp_to_org
from perms.models import AssetPermission
from users.models import User

assert re.fullmatch(r"burrow-jms-[0-9a-f]{12}", os.environ["BURROW_EPHEMERAL_SITE"])
with tmp_to_org(Organization.default()):
    rule = AssetPermission.objects.get(name="Burrow fixture only")
    user = User.objects.get(username="fixture-browser")
    assert rule.users.filter(pk=user.pk).exists()
    rule.users.remove(user)
print("BURROW_RESULT=1")
