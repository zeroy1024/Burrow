"""Seed only the disposable Compose site. Executed via its Django shell."""
import json
import os
import re
import secrets

from accounts.models import Account
from acls.models import LoginAssetACL
from assets.models import Database, Device, FavoriteAsset, Host, Node, Platform, Protocol
from django.conf import settings
from django.db import transaction
from orgs.models import Organization
from orgs.utils import tmp_to_org
from perms.const import ActionChoices
from perms.models import AssetPermission
from users.models import User


def seed():
    project = os.environ["BURROW_EPHEMERAL_SITE"]
    assert re.fullmatch(r"burrow-jms-[0-9a-f]{12}", project)
    assert settings.DATABASES["default"]["HOST"] == "db"
    password = secrets.token_urlsafe(26)
    remote = os.environ["BURROW_EPHEMERAL_ASSET_PASSWORD"]
    org = Organization.default()
    with tmp_to_org(org), transaction.atomic():
        user, _ = User.objects.get_or_create(
            username="fixture-browser",
            defaults={"name": "Burrow integration", "email": "fixture@example.invalid"},
        )
        # The preceding UI suite may have enrolled OTP on this disposable account.
        user.disable_mfa()
        user.set_password(password)
        user.save()
        org.add_member(user)
        reviewer, _ = User.objects.get_or_create(
            username="fixture-reviewer",
            defaults={"name": "Reviewer", "email": "review@example.invalid"},
        )
        org.add_member(reviewer)
        actions = ActionChoices.connect | ActionChoices.copy | ActionChoices.paste
        rule, _ = AssetPermission.objects.get_or_create(
            name="Burrow fixture only", defaults={"actions": actions, "accounts": ["@ALL"]},
        )
        rule.users.add(user)
        for name, protocol, port, platform, username in [
            ("ssh", "ssh", 22, "Linux", "burrow"),
            ("rdp", "rdp", 3389, "Windows-TLS", "desktop"),
            ("vnc", "vnc", 5900, "Linux", "desktop"),
            ("ungranted", "ssh", 22, "Linux", "burrow"),
        ]:
            obj, _ = Host.objects.get_or_create(
                name="burrow-" + name,
                defaults={"address": protocol, "platform": Platform.objects.get(name=platform)},
            )
            if name == "vnc":
                child, _ = Node.org_root().get_or_create_child("Burrow fixtures")
                obj.nodes.set([child])
                rule.nodes.add(child)
            else:
                obj.nodes.add(Node.org_root())
            if name == "rdp":
                FavoriteAsset.objects.get_or_create(asset=obj, user=user)
            Protocol.objects.get_or_create(asset=obj, name=protocol, defaults={"port": port})
            Account.objects.get_or_create(asset=obj, name=username, defaults={"username": username, "secret": remote})
            if name == "ssh":
                control, _ = LoginAssetACL.objects.update_or_create(
                    name="Burrow SSH review", defaults={
                        "users": {"type": "ids", "ids": [str(user.pk)]},
                        "assets": {"type": "ids", "ids": [str(obj.pk)]},
                        "accounts": ["@ALL"], "action": "accept",
                        "reason_enabled": True, "mfa_enabled": False, "review_enabled": True, "review_duration": 0,
                    },
                )
                control.reviewers.add(reviewer)
            if name != "ungranted":
                rule.assets.add(obj)
        # Display-only fixtures: no credentials or network endpoints.
        for model, name, address, platform in [
            (Host, "demo-mac", "192.0.2.11", "macOS"),
            (Device, "demo-switch", "192.0.2.12", "Cisco"),
            (Database, "demo-mysql", "192.0.2.13", "MySQL"),
        ]:
            obj, _ = model.objects.get_or_create(
                name=name, defaults={"address": address, "platform": Platform.objects.get(name=platform)},
            )
            obj.nodes.set([Node.org_root()])
            rule.assets.add(obj)
    if "TEST_CALLBACK" not in os.environ:
        return {"username": user.username, "password": password}

    from django.test import Client
    from oauth2_provider.models import get_application_model

    target = os.environ["TEST_CALLBACK"]
    assert re.fullmatch(r"https://127\.0\.0\.1:\d+/burrow/auth/callback", target)
    app_class = get_application_model()
    with tmp_to_org(org), transaction.atomic():
        public, _ = app_class.objects.get_or_create(
            name="Burrow test only",
            defaults={
                "client_type": app_class.CLIENT_PUBLIC,
                "authorization_grant_type": app_class.GRANT_AUTHORIZATION_CODE,
                "skip_authorization": True,
            },
        )
        public.redirect_uris = target
        public.full_clean()
        public.save()
    # Stand in for the human already logged into their browser. The browser
    # must still authorize via Core, the PKCE redirect, and the real token API.
    browser = Client()
    if not browser.login(username=user.username, password=password):
        raise RuntimeError("fixture login failed")
    cookie = browser.cookies[settings.SESSION_COOKIE_NAME]
    return {"id": public.client_id, "cookie": cookie.key, "value": cookie.value}


print("BURROW_RESULT=" + json.dumps(seed()))
