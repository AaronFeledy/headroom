package providertool

// Hooks are the installer's test seams. Zero values use the real behaviour.
type Hooks struct {
	ByteCap       int64
	FreeSpace     func(string) (uint64, error)
	SyncDirectory func(string) error
	SyncFile      func(string) error
	BeforeCreate  func()
	BeforeSwitch  func() error
	AfterSwitch   func()
	RemoveLocked  func()
}

// WithHooks returns installer with its test seams set.
func WithHooks(installer Installer, h Hooks) Installer {
	installer.hooks = hooks{byteCap: h.ByteCap, freeSpace: h.FreeSpace, syncDirectory: h.SyncDirectory, syncFile: h.SyncFile, beforeCreate: h.BeforeCreate,
		beforeSwitch: h.BeforeSwitch, afterSwitch: h.AfterSwitch, removeLocked: h.RemoveLocked}
	return installer
}
