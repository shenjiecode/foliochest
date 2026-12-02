//go:build !windows

package app

import (
	"errors"
	"reflect"
	"testing"
)

func TestDarwinInstallerUsesOpenWithoutShell(t *testing.T) {
	cmd, err := darwinInstallerCommand("/synthetic/a b.dmg", func(name string) (string, error) {
		if name != "open" {
			return "", errors.New("unexpected lookup " + name)
		}
		return "/synthetic/open", nil
	})
	if err != nil || !reflect.DeepEqual(cmd.Args, []string{"/synthetic/open", "/synthetic/a b.dmg"}) {
		t.Fatal(cmd, err)
	}
	if cmd.Path != "/synthetic/open" || len(cmd.Args) != 2 {
		t.Fatal("open must receive exactly the package path")
	}
	if _, err := darwinInstallerCommand("/synthetic/a.dmg", func(string) (string, error) { return "", errors.New("unavailable") }); err == nil {
		t.Fatal("missing open accepted")
	}
}

func TestLinuxInstallerUsesSystemUIWithoutShellOrSudo(t *testing.T) {
	for _, tc := range []struct {
		desktop   string
		available []string
		want      []string
	}{
		{"GNOME", []string{"gnome-software", "xdg-open"}, []string{"/synthetic/gnome-software", "--local-filename", "/synthetic/a b.rpm"}},
		{"KDE", []string{"plasma-discover", "gnome-software"}, []string{"/synthetic/plasma-discover", "--local-filename", "/synthetic/a b.rpm"}},
		{"", []string{"xdg-open"}, []string{"/synthetic/xdg-open", "/synthetic/a b.rpm"}},
	} {
		cmd, err := linuxInstallerCommand("/synthetic/a b.rpm", tc.desktop, func(name string) (string, error) {
			for _, available := range tc.available {
				if name == available {
					return "/synthetic/" + name, nil
				}
			}
			return "", errors.New("unavailable")
		})
		if err != nil || !reflect.DeepEqual(cmd.Args, tc.want) {
			t.Fatal(cmd, err)
		}
	}
}
