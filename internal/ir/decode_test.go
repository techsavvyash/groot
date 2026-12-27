package ir

import (
	"fmt"
	"strings"
	"testing"
)

func TestDecodeRejectsMalformedProviderDocuments(t *testing.T) {
	input := string(providerFixtures(t)[0])
	replace := func(old, next string) string {
		t.Helper()
		if !strings.Contains(input, old) {
			t.Fatalf("fixture lacks %q", old)
		}
		return strings.Replace(input, old, next, 1)
	}
	cases := map[string]string{
		"duplicates":               replace(`"irVersion":`, `"irVersion":"0.0","irVersion":`),
		"escaped duplicate":        replace(`"irVersion":`, `"irVers\u0069on":"0.0","irVersion":`),
		"case-folded root":         replace(`"irVersion"`, `"IRVersion"`),
		"case-folded module":       replace(`"providers"`, `"Providers"`),
		"extra provider key":       replace(`"scope":`, `"unexpected": {}, "scope":`),
		"extra source key":         replace(`"line":`, `"column": 1, "line":`),
		"missing field":            replace(`"file": "internal/payments/module.go",`, ""),
		"lone UTF-16 surrogate":    replace("NewPaymentService", `NewPayment\ud800Service`),
		"invalid UTF-8":            replace("NewPaymentService", "NewPayment\xffService"),
		"constructor with BOM":     replace("NewPaymentService", "NewPayment\ufeffService"),
		"trailing value":           input + "\n{}",
		"wrong provider owner":     replace("provider:payments/", "provider:checkout/"),
		"wrong port owner":         replace("port:payments/", "port:checkout/"),
		"non-canonical null array": `{"irVersion":"1.0","language":"go","modules":null}`,
	}
	for name, document := range cases {
		t.Run(name, func(t *testing.T) {
			if app, err := Decode([]byte(document)); err == nil {
				t.Fatalf("decoded invalid document: %+v", app)
			}
		})
	}
}

func TestDecodeAcceptsEmptyCollections(t *testing.T) {
	for _, modules := range []string{`[]`, `[{"id":"module:payments","providers":[]}]`} {
		input := fmt.Sprintf(`{"modules":%s,"language":"go","irVersion":"1.0"}`, modules)
		if _, err := Decode([]byte(input)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDecodePreservesUnicodeNativeEvidence(t *testing.T) {
	input := string(providerFixtures(t)[0])
	input = strings.Replace(input, "NewPaymentService", `NewPayment\ud83d\udcb3Service`, 1)
	app, err := Decode([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	if got := app.Modules[0].Providers[0].Constructor; !strings.HasSuffix(got, "NewPayment💳Service") {
		t.Fatalf("constructor unexpectedly changed: %q", got)
	}
}
