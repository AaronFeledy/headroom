package providercli

import "os"

// Platform names a supported OS and architecture: Key is the folder under
// tools/<id>, Executable the file name inside a slot.
type Platform struct{ Key, Executable string }

const (
	unixExecutable    = "antigravity"
	windowsExecutable = "agy.exe"
	// Google's linux/arm64 build fails with any other page size.
	linuxARM64PageSize = 4096
)

// PlatformFor reports the platform for an OS and architecture. musl applies to
// Linux only. pageSize matters only for linux/arm64.
func PlatformFor(goos, goarch string, musl bool, pageSize int) (Platform, bool) {
	switch goos {
	case "linux":
		if goarch == "arm64" && pageSize != linuxARM64PageSize {
			return Platform{}, false
		}
		if goarch != "amd64" && goarch != "arm64" {
			return Platform{}, false
		}
		key := "linux_" + goarch
		if musl {
			key += "_musl"
		}
		return Platform{Key: key, Executable: unixExecutable}, true
	case "darwin":
		if goarch != "amd64" && goarch != "arm64" {
			return Platform{}, false
		}
		return Platform{Key: "darwin_" + goarch, Executable: unixExecutable}, true
	case "windows":
		if goarch != "amd64" && goarch != "arm64" {
			return Platform{}, false
		}
		return Platform{Key: "windows_" + goarch, Executable: windowsExecutable}, true
	}
	return Platform{}, false
}

// hostPlatform detects musl by its loader file, never by running ldd.
func hostPlatform(goos, goarch string) (Platform, bool) {
	musl := false
	if goos == "linux" {
		loader := map[string]string{"amd64": "/lib/libc.musl-x86_64.so.1", "arm64": "/lib/libc.musl-aarch64.so.1"}[goarch]
		if loader != "" {
			_, err := os.Stat(loader)
			musl = err == nil
		}
	}
	return PlatformFor(goos, goarch, musl, os.Getpagesize())
}
