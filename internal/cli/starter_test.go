package cli

import "testing"

func TestTemplateFlag(t *testing.T) {
	for _, args := range [][]string{
		{"order-book", "--template", "books", "--lang=typescript"},
		{"--template=books", "order-book", "--lang", "typescript"},
	} {
		got, err := parseNew(args)
		if err != nil || got.template != "books" || got.language != "typescript" || got.name != "order-book" {
			t.Errorf("%v: %+v, %v", args, got, err)
		}
	}
	for _, args := range [][]string{
		{"demo", "--template", "../outside"},
		{"demo", "--template", "Books"},
		{"demo", "--template="},
		{"--template=books", "demo", "--template=books"},
	} {
		if _, err := parseNew(args); err == nil {
			t.Errorf("accepted invalid template flags %v", args)
		}
	}
}
