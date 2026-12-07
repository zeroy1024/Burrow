from pathlib import Path
import sys
import unittest

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "internal" / "theme"))

import gen as theme_gen


class ThemeGeneratorTests(unittest.TestCase):
    def test_validate_tiers_rejects_cross_tier_violations(self):
        t = theme_gen.T
        base_palette = {"gray": {"1": t("color", "#ffffff", "white")}}
        base_sem = {"color": {"bg": t("color", "{palette.gray.1}", "bg")}}
        base_dark = {"color.bg": "{palette.gray.1}"}
        base_comp = {"card": {"bg": "color.bg"}}

        theme_gen.validate_tiers(base_palette, base_sem, base_dark, base_comp)

        with self.assertRaisesRegex(ValueError, "literals only"):
            theme_gen.validate_tiers(
                {"gray": {"1": t("color", "{palette.gray.2}", "bad")}},
                base_sem, base_dark, base_comp,
            )
        with self.assertRaisesRegex(ValueError, r"palette\.\*"):
            theme_gen.validate_tiers(
                base_palette,
                {"color": {"bg": t("color", "{color.bg}", "bad")}},
                base_dark, base_comp,
            )
        with self.assertRaisesRegex(ValueError, "does not exist in semantic"):
            theme_gen.validate_tiers(
                base_palette, base_sem, {"color.missing": "{palette.gray.1}"}, base_comp,
            )
        with self.assertRaisesRegex(ValueError, "existing semantic path"):
            theme_gen.validate_tiers(
                base_palette, base_sem, base_dark, {"card": {"bg": "palette.gray.1"}},
            )
        with self.assertRaisesRegex(ValueError, "existing semantic path"):
            theme_gen.validate_tiers(
                base_palette, base_sem, base_dark, {"card": {"bg": "#ffffff"}},
            )

    def test_committed_theme_outputs_match_source(self):
        self.assertEqual(
            (ROOT / "internal/theme/tokens.json").read_text(encoding="utf-8"),
            theme_gen.TOKENS_JSON_TEXT,
        )
        self.assertEqual(
            (ROOT / "internal/theme/theme.go").read_text(encoding="utf-8"),
            theme_gen.format_go(theme_gen.THEME_GO_RAW),
        )


if __name__ == "__main__":
    unittest.main()
