import unittest

import i18n


class ScanGoKeysTests(unittest.TestCase):
    def test_recognizes_all_errcode_and_locales_usages(self):
        keys = {
            "kNew", "kWrap", "kWrapf", "kErrorf", "kKey",
            "kNamed", "kNamedText", "kCodeFn", "kCodeConst", "kLocale", "kDesktop", "kRemote",
        }
        placeholders = {
            "kNamed": {"via"},
            "kNamedText": {"count"},
        }
        src = """
package sample

const c errcode.Code = "kCodeConst"

func demo() {
    _ = errcode.New("kNew")
    _ = errcode.Wrap("kWrap", nil)
    _ = errcode.Wrapf("kWrapf", "%s", "x")
    _ = errcode.Errorf("kErrorf", 1)
    _ = errcode.Key("kKey")
    _ = errcode.Named("kNamed", "via", "sudo")
    _ = errcode.NamedText("kNamedText", "count", 2)
    _ = errcode.Code("kCodeFn")
    _ = locales.T("kLocale")
    _ = desktop.Error("kDesktop")
    _ = remote.Error("kRemote")
    // errcode.New("ignoredInLineComment")
    /* errcode.Key("ignoredInBlockComment") */
}
"""
        used, errors = i18n.scan_go_keys(src, "internal/sample/sample.go", keys, placeholders)
        self.assertEqual(errors, [])
        self.assertEqual(used, keys)

    def test_code_constant_allows_parameterized_key(self):
        keys = {"policyVia"}
        placeholders = {"policyVia": {"via"}}
        src = """
const codeVia errcode.Code = "policyVia"
var other = errcode.Code("policyVia")
"""
        used, errors = i18n.scan_go_keys(src, "internal/sample/sample.go", keys, placeholders)
        self.assertEqual(errors, [])
        self.assertEqual(used, {"policyVia"})

    def test_reports_unknown_keys_and_placeholder_mismatches(self):
        keys = {"plainKey", "paramKey"}
        placeholders = {"paramKey": {"via", "count"}}
        src = """
func bad() {
    _ = errcode.New("missingKey")
    _ = errcode.Code("missingCode")
    const x errcode.Code = "missingConst"
    _ = errcode.Named("plainKey", "via", "x")
    _ = errcode.NamedText("paramKey", "via", "x")
    _ = errcode.Key("paramKey")
    _ = errcode.New("paramKey")
}
"""
        used, errors = i18n.scan_go_keys(src, "internal/sample/bad.go", keys, placeholders)
        self.assertEqual(used, {"plainKey", "paramKey"})
        self.assertEqual(len(errors), 7)
        self.assertTrue(any("unknown locale key 'missingKey'" in e for e in errors))
        self.assertTrue(any("unknown locale key 'missingCode'" in e for e in errors))
        self.assertTrue(any("unknown locale key 'missingConst'" in e for e in errors))
        self.assertTrue(any("errcode.Named used for key without placeholders 'plainKey'" in e for e in errors))
        self.assertTrue(any("errcode.NamedText('paramKey') missing placeholder(s) ['count']" in e for e in errors))
        self.assertTrue(any("errcode.Key used for parameterized key 'paramKey'" in e for e in errors))
        self.assertTrue(any("errcode.New used for parameterized key 'paramKey'" in e for e in errors))


if __name__ == "__main__":
    unittest.main()
