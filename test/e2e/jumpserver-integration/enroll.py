"""Enroll a fresh OTP authenticator for the generated integration user."""
import os
import re
import time

import pyotp
from acls.models import LoginAssetACL
from orgs.models import Organization
from orgs.utils import tmp_to_org
from users.models import User
from users.utils import otp_digest

assert re.fullmatch(r"burrow-jms-[0-9a-f]{12}", os.environ["BURROW_EPHEMERAL_SITE"])
with tmp_to_org(Organization.default()):
    user = User.objects.get(username="fixture-browser", name="Burrow integration")
    seed = pyotp.random_base32()
    user.otp_secret_key = seed
    user.enable_mfa()
    user.save()
    rule = LoginAssetACL.objects.get(name="Burrow SSH review")
    rule.mfa_enabled = True
    rule.save()
    authenticator = pyotp.TOTP(seed, digest=otp_digest)
    remaining = authenticator.interval - time.time() % authenticator.interval
    if remaining < 10:
        time.sleep(remaining + 0.2)
    print("BURROW_RESULT=" + authenticator.now())
