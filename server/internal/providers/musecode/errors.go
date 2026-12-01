package musecode

import "errors"

var (
	errSignedOut      = errors.New("musecode: signed out")
	errAuthUnreadable = errors.New("musecode: auth file unreadable")
	errUsageResponse  = errors.New("musecode: usage response changed")
)
