package linuxdesktop

import (
	"reflect"
	"testing"
)

func TestGNOMEDesktopIsFoundInUbuntusDesktopList(t *testing.T) {
	cases := map[string]bool{
		"ubuntu:GNOME":          true,
		"GNOME":                 true,
		"gnome":                 true,
		"KDE":                   false,
		"":                      false,
		"GNOME-Flashback:GNOME": true,
	}
	for in, want := range cases {
		if got := isGNOMEDesktop(in); got != want {
			t.Errorf("isGNOMEDesktop(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestGVariantStringListRoundTrip(t *testing.T) {
	cases := map[string][]string{
		"@as []\n": nil,
		"[]":       nil,
		"['ubuntu-dock@ubuntu.com', 'ding@rastersoft.com']\n": {"ubuntu-dock@ubuntu.com", "ding@rastersoft.com"},
		"['one@x']": {"one@x"},
	}
	for in, want := range cases {
		got := parseGVariantStringList(in)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("parse(%q) = %#v, want %#v", in, got, want)
		}
		if again := parseGVariantStringList(formatGVariantStringList(got)); !reflect.DeepEqual(again, want) {
			t.Errorf("round trip of %q = %#v, want %#v", in, again, want)
		}
	}
	if got := formatGVariantStringList(nil); got != "@as []" {
		t.Errorf("format(nil) = %q, want @as []", got)
	}
}

func TestEnablingTheExtensionKeepsOtherExtensions(t *testing.T) {
	list := []string{"ubuntu-dock@ubuntu.com"}
	list = appendMissing(list, "winsentinel@winsentinel.local")
	list = appendMissing(list, "winsentinel@winsentinel.local")
	want := []string{"ubuntu-dock@ubuntu.com", "winsentinel@winsentinel.local"}
	if !reflect.DeepEqual(list, want) {
		t.Fatalf("appendMissing = %#v, want %#v", list, want)
	}
	if got := without(list, "winsentinel@winsentinel.local"); !reflect.DeepEqual(got, []string{"ubuntu-dock@ubuntu.com"}) {
		t.Fatalf("without = %#v", got)
	}
}
