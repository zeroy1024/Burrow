"""Check the generated user signed in without exposing any credential."""
import os
import re

from users.models import User

assert re.fullmatch(r"burrow-jms-[0-9a-f]{12}", os.environ["BURROW_EPHEMERAL_SITE"])
user = User.objects.get(username="fixture-browser")
assert user.last_login is not None
print("BURROW_RESULT=active")
