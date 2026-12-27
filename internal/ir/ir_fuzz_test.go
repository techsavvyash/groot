package ir

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func providerFixtures(tb testing.TB) [][]byte {
	tb.Helper()
	var fixtures [][]byte
	for _, language := range []string{"go", "typescript"} {
		data, err := os.ReadFile("../../tests/conformance/" + language + ".json")
		if err != nil {
			tb.Fatal(err)
		}
		if _, err := Decode(data); err != nil {
			tb.Fatal(err)
		}
		fixtures = append(fixtures, data)
	}
	return fixtures
}

func FuzzProviderIRJSON(f *testing.F) {
	for _, fixture := range providerFixtures(f) {
		f.Add(fixture)
	}
	f.Add([]byte(`{"irVersion":"1.0","language":"go","modules":[]}`))
	f.Add([]byte(`{"irVersion":"1.0","language":"go","modules":[],"extra":true}`))
	f.Add([]byte(`{"irVersion":"1.0","language":"go","modules":[{"id":"module:a","Providers":[]}]}`))
	f.Add([]byte(`{"irVersion":"1.0","language":"go","modules":null}`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		app, err := Decode(raw)
		if err != nil {
			return
		}
		if !utf8.Valid(raw) {
			t.Fatal("IR reader accepted invalid UTF-8")
		}
		canonical, err := json.Marshal(app)
		if err != nil {
			t.Fatal(err)
		}
		var before, after any
		from := json.NewDecoder(bytes.NewReader(raw))
		from.UseNumber()
		if err := from.Decode(&before); err != nil {
			t.Fatal(err)
		}
		to := json.NewDecoder(bytes.NewReader(canonical))
		to.UseNumber()
		if err := to.Decode(&after); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(before, after) {
			t.Fatal("accepted JSON changed meaning when encoded", string(raw), string(canonical))
		}
	})
}

func FuzzProviderIRValidation(f *testing.F) {
	for _, raw := range providerFixtures(f) {
		fixture, err := Decode(raw)
		if err != nil {
			f.Fatal(err)
		}
		p := fixture.Modules[0].Providers[0]
		for field := byte(0); field < 10; field++ {
			f.Add(p.Constructor, field)
		}
	}
	f.Add("\xff", byte(0))
	f.Add("x\ufeff", byte(0))
	f.Add("internal/../module.go", byte(1))
	f.Add("port:payments/inbound/PaymentCreator", byte(2))
	f.Fuzz(func(t *testing.T, value string, field byte) {
		p := Provider{
			ID: "provider:payments/PaymentService", Constructor: "NewPaymentService", Scope: "application",
			Ports:  []string{"port:payments/inbound/PaymentCreator", "port:payments/inbound/PaymentRefunder"},
			Source: Location{File: "internal/payments/module.go", Line: 9},
		}
		app := Application{Version: Version, Language: "go", Modules: []Module{{ID: "module:payments", Providers: []Provider{p}}}}
		provider := &app.Modules[0].Providers[0]
		mustReject := false
		switch field % 10 {
		case 0:
			provider.Constructor = value
			mustReject = !utf8.ValidString(value) || strings.ContainsRune(value, '\ufeff')
		case 1:
			provider.Source.File = value
		case 2:
			provider.Ports[1] = value
			mustReject = value <= provider.Ports[0] || !strings.HasPrefix(value, "port:payments/")
		case 3:
			provider.ID = value
			mustReject = !strings.HasPrefix(value, "provider:payments/")
		case 4:
			app.Modules[0].ID = value
			mustReject = value != "module:payments"
		case 5:
			app.Version = value
			mustReject = value != Version
		case 6:
			provider.Scope = value
			mustReject = value != "application"
		case 7:
			app.Modules = append(app.Modules, Module{ID: value, Providers: []Provider{}})
			mustReject = value <= app.Modules[0].ID
		case 8:
			other := p
			other.ID = value
			app.Modules[0].Providers = append(app.Modules[0].Providers, other)
			mustReject = true // The copied provider binds the same ports.
		case 9:
			app.Language = value
			mustReject = value != "go" && value != "typescript"
		}
		if err := app.Validate(); err != nil {
			return
		}
		if mustReject {
			t.Fatalf("accepted invalid field %d = %q", field%10, value)
		}
		data, err := json.Marshal(app)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := Decode(data)
		if err != nil || !reflect.DeepEqual(app, decoded) {
			t.Fatalf("accepted IR does not round-trip: %s (%v)", data, err)
		}
	})
}
