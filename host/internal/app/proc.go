package app

func windowsExitSignal(code uint32) (int, bool) {
	// The default console handler uses STATUS_CONTROL_C_EXIT for both
	// Ctrl+C and Ctrl+Break. Report the shell status associated with SIGINT.
	if code == 0xc000013a {
		return 2, true
	}
	return 0, false
}
