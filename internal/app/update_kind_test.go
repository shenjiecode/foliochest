package app

import "testing"

func TestPackageKindRecognizesInstallerExtensions(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"foliochest-1.2.3-darwin-arm64.dmg", "dmg"},
		{"foliochest-1.2.3-darwin-amd64.dmg", "dmg"},
		{"foliochest-1.2.3-windows-amd64-setup.exe", "exe"},
		{"foliochest-1.2.3-linux-amd64.rpm", "rpm"},
		{"foliochest-1.2.3-linux-amd64.deb", "deb"},
		{"synthetic.txt", ""},
		{"noextension", ""},
		{"archive.tar.dmg.bak", ""},
	} {
		if got := packageKind(tc.name); got != tc.want {
			t.Fatalf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}
