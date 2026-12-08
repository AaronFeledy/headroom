package providertool

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/AaronFeledy/claude-usage-widget/server/providercli"
)

var (
	ErrBusy                = errors.New("another installation or removal of this tool is running")
	ErrManifestUnavailable = errors.New("could not read Google's release list")
	ErrManifestInvalid     = errors.New("Google's release list is not in the expected format")
	ErrDownload            = errors.New("could not download the release")
	ErrChecksum            = errors.New("the download does not match Google's checksum")
	ErrArchive             = errors.New("the download is not the expected package")
	ErrNoSpace             = errors.New("not enough free disk space")
	ErrUnsafeDirectory     = errors.New("Headroom's tools folder is not safe to use")
	ErrWrite               = errors.New("could not write Headroom's tools folder")

	errUnknownTool = errors.New("Headroom has no installer for this tool")
)

// Code returns the helper protocol's failure code for an error from Install or
// Remove. An error with no more specific code is write_failed.
func Code(err error) string {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "cancelled"
	case errors.Is(err, ErrBusy):
		return "busy"
	case errors.Is(err, providercli.ErrUnsupportedPlatform), errors.Is(err, errUnknownTool):
		return "unsupported_platform"
	case errors.Is(err, ErrManifestUnavailable):
		return "manifest_unavailable"
	case errors.Is(err, ErrManifestInvalid):
		return "manifest_invalid"
	case errors.Is(err, ErrDownload):
		return "download_failed"
	case errors.Is(err, ErrChecksum):
		return "checksum_mismatch"
	case errors.Is(err, ErrArchive):
		return "archive_invalid"
	case errors.Is(err, ErrNoSpace):
		return "no_space"
	case errors.Is(err, ErrUnsafeDirectory):
		return "unsafe_directory"
	}
	return "write_failed"
}

// unsafeAt names the local path that failed. cause is local: a path check or
// a file-system error, never network data.
func unsafeAt(path string, cause error) error {
	return fmt.Errorf("%w: %s: %v", ErrUnsafeDirectory, path, cause)
}

// untrustedAncestor reports rule A's own message, which already names the
// directory, without the reader package's prefix.
func untrustedAncestor(cause error) error {
	return fmt.Errorf("%w: %s", ErrUnsafeDirectory, strings.TrimPrefix(cause.Error(), "providercli: "))
}

func writeFailed(cause error) error { return fmt.Errorf("%w: %v", ErrWrite, cause) }
