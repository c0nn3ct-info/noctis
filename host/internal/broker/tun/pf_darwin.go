package tun

const pfctlPath = "/sbin/pfctl"

func realRunner() Runner { return execRunner(pfctlPath) }
