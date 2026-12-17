package main

import (
	"os"
	"runtime"

	"noctis/internal/core"
	"noctis/internal/domain"
)

// cronetReady reports whether the sing-box at singBoxPath has the cronet
// library it needs to run a NaïveProxy outbound. The CLI asks the same
// question of the same sing-box, so the rule lives in internal/core.
func cronetReady(singBoxPath, goos string, stat func(string) (os.FileInfo, error)) bool {
	return core.CronetReady(singBoxPath, goos, stat)
}

// naiveReady is whether this helper can run NaïveProxy servers: a located
// sing-box with the cronet library beside it, and a version that is not known
// to be older than 1.13 (the release that added the outbound). It reads the
// cached version and never waits on a probe. A version the probe has not
// produced yet is not judged: it is offered, since on Linux and Windows the
// library ships only in 1.13+ archives and a cold first hello must not refuse a
// working setup. Only a known version below 1.13, or a missing library, drops it.
func naiveReady() bool { return naiveReadyOn(runtime.GOOS) }

func naiveReadyOn(goos string) bool {
	c, ok := cores["sing-box"]
	if !ok {
		return false
	}
	path, err := c.Locate()
	if err != nil || !cronetReady(path, goos, os.Stat) {
		return false
	}
	major, minor, known := domain.Semver2(versionAsync(c).value())
	return !known || major > 1 || (major == 1 && minor >= 13)
}

// helloFeatures is the capability list hello reports.
func helloFeatures() []string {
	features := []string{"fetch", "route", "interfaces", "diagnostics", "local-rule-sets", "delay", "delay-xray", "delay-mihomo", "listen-port"}
	if naiveReady() {
		features = append(features, "naive")
	}
	return features
}
