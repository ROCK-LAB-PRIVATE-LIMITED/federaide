package config

import (
	"errors"
	"testing"
)

func TestRegressionLegacyMigration(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	ks := NewKeystore(NewPaths(t.TempDir()), false)
	if err := ks.Unlock("password"); err != nil {
		t.Fatal(err)
	}
	set := func(k, v string) {
		if e := ks.Set(k, v); e != nil {
			t.Fatal(e)
		}
	}
	migrate := func() (string, error) { return ks.MigrateLegacySecret("current", "count", "part", "old") }
	set("old", "old-value")
	set("part0", "first")
	set("count", "2")
	if _, e := migrate(); e == nil {
		t.Fatal("partial migration")
	}
	if s, e := ks.Get("part0"); s != "first" || e != nil {
		t.Fatal("failed migration lost data")
	}
	set("part1", "last")
	set("part2", "untouched")
	if s, e := migrate(); e != nil || s != "firstlast" {
		t.Fatal("join failed", e)
	}
	for _, k := range []string{"count", "old", "part0", "part1"} {
		if _, e := ks.Get(k); !errors.Is(e, ErrSecretNotFound) {
			t.Fatal("legacy key retained", k, e)
		}
	}
	if s, e := ks.Get("part2"); s != "untouched" || e != nil {
		t.Fatal("overbroad cleanup")
	}
	if s, e := ks.Get("current"); s != "firstlast" || e != nil {
		t.Fatal("missing destination")
	}
}
