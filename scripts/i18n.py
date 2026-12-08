#!/usr/bin/env python3
"""Check complete app catalogs and prevent new untranslated source literals."""

import json
import re
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
CATALOGS = ROOT / "internal" / "desktop" / "locales"
GO_TOKENS = re.compile(r'//[^\n]*|/\*[\s\S]*?\*/|"(?:\\.|[^"\\])*"|`[^`]*`')
GO_FUNCTION = re.compile(r"^func\s+(?:\([^\n]*?\)\s+)?(\w+)\s*\(", re.MULTILINE)
HAN = re.compile(r"[\u3400-\u4dbf\u4e00-\u9fff]")
CJK_PUNCT = re.compile(r"[，。；：！？、“”‘’（）【】]")
PRINTF = re.compile(r"%(?:\[\d+\])?[-+#0 ]*(?:\d+|\*)?(?:\.(?:\d+|\*))?(?:\[\d+\])?[a-zA-Z%]")
LOCALE_CALL = re.compile(r'\b(locales)\.(T|Fn|Key|Err|Errf|Named)\(\s*"([^"]+)"')
ERRCODE_CALL = re.compile(r'\b(errcode)\.(New|Wrap|Wrapf|Errorf|Named|Key|NamedText|Code)\(\s*"([^"]+)"')
ERRCODE_CONST = re.compile(r'\berrcode\.Code\s*=\s*"([^"]+)"')
STRING_LIT = re.compile(r'"((?:\\.|[^"\\])*)"')


def strip_comments(text):
    """Blank out Go comments while preserving string literals and line numbers."""
    def replace(match):
        token = match.group()
        if token.startswith(("//", "/*")):
            return re.sub(r"[^\n]", " ", token)
        return token

    return GO_TOKENS.sub(replace, text)


def scan_go_keys(text, relative, keys, placeholders):
    """Return (used_keys, errors) from locales.* and errcode.* usages in Go source."""
    stripped = strip_comments(text)
    used_keys = set()
    errors = []

    for pattern in (LOCALE_CALL, ERRCODE_CALL):
        for match in pattern.finditer(stripped):
            pkg, fn, key = match.group(1), match.group(2), match.group(3)
            line = stripped.count("\n", 0, match.start()) + 1
            if key not in keys:
                errors.append(f"{relative}:{line}: unknown locale key {key!r}")
                continue
            used_keys.add(key)
            if pkg == "errcode" and fn == "Code":
                continue
            expected_ph = placeholders.get(key, set())
            is_named = fn == "Named" or (pkg == "errcode" and fn == "NamedText")
            if is_named:
                if not expected_ph:
                    errors.append(f"{relative}:{line}: {pkg}.{fn} used for key without placeholders {key!r}")
                else:
                    body = extract_balanced_call(stripped, match.end())
                    lits = set(STRING_LIT.findall(body))
                    missing = expected_ph - lits
                    if missing:
                        errors.append(f"{relative}:{line}: {pkg}.{fn}({key!r}) missing placeholder(s) {sorted(missing)}")
            elif expected_ph:
                hint = "locales.Named" if pkg == "locales" else "errcode.Named or errcode.NamedText"
                errors.append(f"{relative}:{line}: {pkg}.{fn} used for parameterized key {key!r}; use {hint}")

    for match in ERRCODE_CONST.finditer(stripped):
        key = match.group(1)
        line = stripped.count("\n", 0, match.start()) + 1
        if key not in keys:
            errors.append(f"{relative}:{line}: unknown locale key {key!r}")
            continue
        used_keys.add(key)

    return used_keys, errors


def extract_balanced_call(text, start):
    """Given index right after '(', return slice inside matching ')'."""
    depth = 1
    i = start
    while i < len(text) and depth > 0:
        ch = text[i]
        if ch in ('"', "'", "`"):
            i += 1
            if ch == "`":
                end = text.find("`", i)
                i = len(text) if end == -1 else end + 1
            else:
                while i < len(text):
                    if text[i] == "\\":
                        i += 2
                    elif text[i] == ch:
                        i += 1
                        break
                    else:
                        i += 1
            continue
        if ch == "(":
            depth += 1
        elif ch == ")":
            depth -= 1
            if depth == 0:
                return text[start:i]
        i += 1
    return text[start:]

LEGACY_UNUSED_KEYS = set()

# These literals are bilingual search terms or existing user-editable sample
# catalog data. They are never translated at a general text-rendering boundary.
LITERAL_DATA = {
    "internal/desktop/catalog.go": {"demoGroups", "groupDeleteDestination"},
    "internal/desktop/settings.go": {"settingsCategoryHasMatch", "terminalColorSettings"},
    "internal/desktop/credentials_ui.go": {"credentialGroup"},
    "internal/desktop/application_security.go": {"securitySettingsMatch"},
}


def load_catalog(path):
    def unique_pairs(pairs):
        result = {}
        for key, value in pairs:
            if key in result:
                raise ValueError(f"{path.name}: duplicate key {key}")
            result[key] = value
        return result

    return json.loads(path.read_text(encoding="utf-8"), object_pairs_hook=unique_pairs)


def main():
    source = load_catalog(CATALOGS / "zh-Hans.json")
    english = load_catalog(CATALOGS / "en.json")
    keys = {key for key in source if not key.startswith("@")}
    errors = []
    english_keys = {key for key in english if not key.startswith("@")}
    for key in sorted(keys - english_keys):
        errors.append(f"en.json: missing {key}")
    for key in sorted(english_keys - keys):
        errors.append(f"en.json: unknown {key}")
    for key in sorted(keys & english_keys):
        translated = english[key]
        if not isinstance(translated, str) or not translated.strip():
            errors.append(f"en.json: empty message {key}")
            continue
        if HAN.search(translated):
            errors.append(f"en.json: untranslated Chinese in {key}")
        expected = [item for item in PRINTF.findall(source[key]) if item != "%%"]
        actual = [item for item in PRINTF.findall(translated) if item != "%%"]
        if actual != expected:
            errors.append(f"en.json: printf arguments differ in {key}: {expected} != {actual}")

    used_keys = set()
    placeholders = {
        key[1:]: set(meta.get("placeholders", {}).keys())
        for key, meta in source.items()
        if key.startswith("@") and key != "@@locale" and isinstance(meta, dict) and meta.get("placeholders")
    }
    for path in sorted((ROOT / "internal").rglob("*.go")):
        if path.parent == CATALOGS:
            continue
        text = path.read_text(encoding="utf-8")
        relative = path.relative_to(ROOT).as_posix()
        file_used, file_errors = scan_go_keys(text, relative, keys, placeholders)
        used_keys.update(file_used)
        errors.extend(file_errors)
        if path.name.endswith("_test.go"):
            continue
        functions = list(GO_FUNCTION.finditer(text))
        for token in GO_TOKENS.finditer(text):
            literal = token.group()
            if literal.startswith(("//", "/*")) or (not HAN.search(literal) and not CJK_PUNCT.search(literal)):
                continue
            function = ""
            for declaration in functions:
                if declaration.start() > token.start():
                    break
                function = declaration.group(1)
            if function in LITERAL_DATA.get(relative, set()):
                continue
            line = text.count("\n", 0, token.start()) + 1
            errors.append(f"{relative}:{line}: untranslated source literal")

    for key in sorted(keys):
        if key not in LEGACY_UNUSED_KEYS and key not in used_keys:
            errors.append(f"zh-Hans.json: unused locale key {key}")

    if errors:
        raise SystemExit("\n".join(errors))
    print(f"i18n: {len(keys)} messages; complete zh-Hans/en catalogs; source literals checked")


if __name__ == "__main__":
    main()
