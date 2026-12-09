//go:build windows

package cli

func watchTerminalResize(_ bool) (<-chan struct{}, func()) {
	return nil, func() {}
}
