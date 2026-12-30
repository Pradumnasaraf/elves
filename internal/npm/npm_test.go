package npm

import (
	"reflect"
	"testing"
)

func TestParseOutdated(t *testing.T) {
	out := []byte(`{
  "semver": {"current": "6.3.0", "wanted": "6.3.1", "latest": "7.7.2", "dependent": "app"},
  "chalk": {"current": "4.1.2", "wanted": "4.1.2", "latest": "5.4.1", "dependent": "app"},
  "missing": {"wanted": "1.0.0", "latest": "1.0.0", "dependent": "app"},
  "pinned": {"current": "2.0.0", "wanted": "2.0.0", "latest": "2.0.0", "dependent": "app"}
}`)
	got, err := ParseOutdated(out)
	if err != nil {
		t.Fatal(err)
	}
	want := []Upgrade{
		{Name: "chalk", Current: "4.1.2", Latest: "5.4.1"},
		{Name: "semver", Current: "6.3.0", Latest: "7.7.2"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if s := got[0].Spec(); s != "chalk@5.4.1" {
		t.Fatalf("Spec() = %q", s)
	}
}

func TestParseOutdatedEmpty(t *testing.T) {
	for _, in := range []string{"", "{}"} {
		got, err := ParseOutdated([]byte(in))
		if err != nil || len(got) != 0 {
			t.Fatalf("ParseOutdated(%q) = %v, %v", in, got, err)
		}
	}
}

func TestParseTry(t *testing.T) {
	for spec, want := range map[string]Upgrade{
		"left-pad@1.3.0":               {Name: "left-pad", Latest: "1.3.0"},
		"@scope/pkg@2.0.0":             {Name: "@scope/pkg", Latest: "2.0.0"},
		"./vendor/colorz-2.0.0.tgz":    {Name: "colorz", Latest: "2.0.0", Source: "./vendor/colorz-2.0.0.tgz"},
		"./vendor/my-lib-1.0.0-rc.tgz": {Name: "my-lib", Latest: "1.0.0-rc", Source: "./vendor/my-lib-1.0.0-rc.tgz"},
	} {
		got, err := ParseTry(spec)
		if err != nil || got != want {
			t.Errorf("ParseTry(%q) = %+v, %v; want %+v", spec, got, err, want)
		}
	}
	for _, bad := range []string{"left-pad", "@scope/pkg", "pkg@", "./vendor/colorz.tgz"} {
		if _, err := ParseTry(bad); err == nil {
			t.Errorf("ParseTry(%q) succeeded", bad)
		}
	}
	if s := (Upgrade{Name: "colorz", Latest: "2.0.0", Source: "./vendor/colorz-2.0.0.tgz"}).String(); s != "add ./vendor/colorz-2.0.0.tgz" {
		t.Errorf("String() = %q", s)
	}
}
