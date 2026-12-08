package providercli_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

func TestDataRoot(t *testing.T) {
	cases := []struct {
		name, goos, home string
		env              map[string]string
		want             string
		err              error
	}{
		{name: "linux default", goos: "linux", home: "/home/u", want: "/home/u/.local/share/headroom"},
		{name: "linux XDG_DATA_HOME", goos: "linux", home: "/home/u", env: map[string]string{"XDG_DATA_HOME": "/data"}, want: "/data/headroom"},
		{name: "linux relative XDG_DATA_HOME ignored", goos: "linux", home: "/home/u", env: map[string]string{"XDG_DATA_HOME": "data"}, want: "/home/u/.local/share/headroom"},
		{name: "linux install root wins", goos: "linux", home: "/home/u", env: map[string]string{"HEADROOM_INSTALL_ROOT": "/opt/headroom", "XDG_DATA_HOME": "/data"}, want: "/opt/headroom"},
		{name: "linux relative install root ignored", goos: "linux", home: "/home/u", env: map[string]string{"HEADROOM_INSTALL_ROOT": "headroom"}, want: "/home/u/.local/share/headroom"},
		{name: "linux missing HOME", goos: "linux", err: providercli.ErrNoHome},
		{name: "linux missing HOME with XDG_DATA_HOME", goos: "linux", env: map[string]string{"XDG_DATA_HOME": "/data"}, want: "/data/headroom"},
		{name: "darwin default", goos: "darwin", home: "/Users/u", env: map[string]string{"XDG_DATA_HOME": "/data"}, want: "/Users/u/Library/Application Support/Headroom"},
		{name: "darwin install root wins", goos: "darwin", home: "/Users/u", env: map[string]string{"HEADROOM_INSTALL_ROOT": "/opt/headroom"}, want: "/opt/headroom"},
		{name: "darwin missing HOME", goos: "darwin", err: providercli.ErrNoHome},
		{name: "windows default", goos: "windows", home: `C:\Users\u`, env: map[string]string{"LOCALAPPDATA": `C:\Users\u\AppData\Local`}, want: `C:\Users\u\AppData\Local\Headroom`},
		{name: "windows install root wins", goos: "windows", env: map[string]string{"HEADROOM_INSTALL_ROOT": `D:\Headroom`, "LOCALAPPDATA": `C:\Users\u\AppData\Local`}, want: `D:\Headroom`},
		{name: "windows relative install root ignored", goos: "windows", env: map[string]string{"HEADROOM_INSTALL_ROOT": `Headroom`, "LOCALAPPDATA": `C:\Users\u\AppData\Local`}, want: `C:\Users\u\AppData\Local\Headroom`},
		{name: "windows missing LOCALAPPDATA", goos: "windows", home: `C:\Users\u`, err: providercli.ErrNoHome},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := providercli.DataRoot(tc.goos, tc.home, func(key string) string { return tc.env[key] })
			if got != tc.want || !errors.Is(err, tc.err) {
				t.Fatalf("DataRoot() = %q, %v; want %q, %v", got, err, tc.want, tc.err)
			}
		})
	}
}

func TestPlatformFor(t *testing.T) {
	cases := []struct {
		goos, goarch string
		musl         bool
		pageSize     int
		want         providercli.Platform
		ok           bool
	}{
		{"linux", "amd64", false, 4096, providercli.Platform{Key: "linux_amd64", Executable: "antigravity"}, true},
		{"linux", "arm64", false, 4096, providercli.Platform{Key: "linux_arm64", Executable: "antigravity"}, true},
		{"linux", "amd64", true, 4096, providercli.Platform{Key: "linux_amd64_musl", Executable: "antigravity"}, true},
		{"linux", "arm64", true, 4096, providercli.Platform{Key: "linux_arm64_musl", Executable: "antigravity"}, true},
		{"darwin", "amd64", false, 4096, providercli.Platform{Key: "darwin_amd64", Executable: "antigravity"}, true},
		{"darwin", "arm64", false, 16384, providercli.Platform{Key: "darwin_arm64", Executable: "antigravity"}, true},
		{"windows", "amd64", false, 4096, providercli.Platform{Key: "windows_amd64", Executable: "agy.exe"}, true},
		{"windows", "arm64", false, 4096, providercli.Platform{Key: "windows_arm64", Executable: "agy.exe"}, true},
		{"linux", "arm64", false, 16384, providercli.Platform{}, false},
		{"linux", "386", false, 4096, providercli.Platform{}, false},
		{"android", "arm64", false, 4096, providercli.Platform{}, false},
		{"freebsd", "amd64", false, 4096, providercli.Platform{}, false},
	}
	for _, tc := range cases {
		got, ok := providercli.PlatformFor(tc.goos, tc.goarch, tc.musl, tc.pageSize)
		if got != tc.want || ok != tc.ok {
			t.Errorf("PlatformFor(%s, %s, musl=%v, %d) = %+v, %v; want %+v, %v", tc.goos, tc.goarch, tc.musl, tc.pageSize, got, ok, tc.want, tc.ok)
		}
	}
}

func TestValidVersionAndSlot(t *testing.T) {
	versions := map[string]bool{"1.5.26": true, "12345.0.1": true, "1.5": false, "1.5.26-rc1": false, "1.5.123456": false, "v1.5.26": false, "": false}
	for version, want := range versions {
		if got := providercli.ValidVersion(version); got != want {
			t.Errorf("ValidVersion(%q) = %v, want %v", version, got, want)
		}
	}
	hex32 := "0123456789abcdef0123456789abcdef"
	slots := map[string]bool{hex32 + "-0a1b2c3d": true, hex32: false, hex32 + "-0A1B2C3D": false, hex32 + "-0a1b2c3": false, "../" + hex32[3:] + "-0a1b2c3d": false}
	for slot, want := range slots {
		if got := providercli.ValidSlot(slot); got != want {
			t.Errorf("ValidSlot(%q) = %v, want %v", slot, got, want)
		}
	}
}

func TestSignInCommand(t *testing.T) {
	long := "/" + strings.Repeat("d", 185) + "/agy"
	if len(long) != 190 {
		t.Fatalf("long path has %d characters", len(long))
	}
	cases := []struct{ name, goos, path, want string }{
		{"unix with a space", "linux", "/home/u/my tools/agy", `AGY_CLI_DISABLE_AUTO_UPDATE=true '/home/u/my tools/agy'`},
		{"unix with a quote", "darwin", "/Users/o'neil/agy", `AGY_CLI_DISABLE_AUTO_UPDATE=true '/Users/o'\''neil/agy'`},
		{"unix over 200 characters", "linux", long, "'" + long + "'"},
		{"windows plain", "windows", `C:\Users\u\AppData\Local\Headroom\tools\antigravity\windows_amd64\versions\x\agy.exe`, `C:\Users\u\AppData\Local\Headroom\tools\antigravity\windows_amd64\versions\x\agy.exe`},
		{"windows with a space", "windows", `C:\Users\Jane Doe\agy.exe`, `& 'C:\Users\Jane Doe\agy.exe'`},
		{"windows with a quote", "windows", `C:\Users\O'Neil\agy.exe`, `& 'C:\Users\O''Neil\agy.exe'`},
	}
	for _, tc := range cases {
		if got := providercli.SignInCommand(tc.goos, tc.path); got != tc.want {
			t.Errorf("%s: SignInCommand() = %q, want %q", tc.name, got, tc.want)
		}
	}
}
