package providertool

import (
	"regexp"
	"strings"

	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

const (
	toolID          = "antigravity"
	manifestBaseURL = "https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/"
	releaseBaseURL  = "https://storage.googleapis.com/antigravity-public/antigravity-cli/"
	// tarEntryName is the only file a Unix release archive may hold.
	tarEntryName = "antigravity"
	approxBytes  = 320 << 20
)

// artifact is Google's release for one platform key: the folder and file at
// the end of its URL, and whether it is a one-file tar.gz or the bare
// executable.
type artifact struct {
	folder, file string
	tarball      bool
}

var artifacts = map[string]artifact{
	"linux_amd64":      {"linux-x64", "cli_linux_x64.tar.gz", true},
	"linux_arm64":      {"linux-arm", "cli_linux_arm64.tar.gz", true},
	"linux_amd64_musl": {"linux-x64-musl", "cli_linux_x64_musl.tar.gz", true},
	"linux_arm64_musl": {"linux-arm-musl", "cli_linux_arm64_musl.tar.gz", true},
	"darwin_amd64":     {"darwin-x64", "cli_mac_x64.tar.gz", true},
	"darwin_arm64":     {"darwin-arm", "cli_mac_arm64.tar.gz", true},
	"windows_amd64":    {"windows-x64", "cli_windows_x64.exe", false},
	"windows_arm64":    {"windows-arm", "cli_windows_arm64.exe", false},
}

// ApproxBytes is the tool's approximate download size, for consent text only.
func ApproxBytes(tool providercli.Tool) int64 {
	if tool.ID == toolID {
		return approxBytes
	}
	return 0
}

func manifestURL(key string) string { return manifestBaseURL + key + ".json" }

// releaseURLPattern matches exactly the release URL for version and this
// artifact; the build number is the only free part.
func (a artifact) releaseURLPattern(version string) *regexp.Regexp {
	return regexp.MustCompile("^" + regexp.QuoteMeta(releaseBaseURL+version+"-") + "[0-9]{1,32}" +
		regexp.QuoteMeta("/"+a.folder+"/"+a.file) + "$")
}

func validSHA512(digest string) bool {
	if len(digest) != 128 {
		return false
	}
	return strings.Trim(digest, "0123456789abcdef") == ""
}
