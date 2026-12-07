package service

import (
	"errors"
	"strconv"
	"strings"
)

// GroupName is the group the capture core runs under, which pf lets out.
const GroupName = "noctis-gw"

// gidRanges are searched in order for a free id: 380-399 first, where every
// bench so far put the group, then the rest of macOS's 300-499 system block.
var gidRanges = [][2]int{{380, 399}, {300, 499}}

// PickGID finds the gateway group, or creates it on the first id that no group
// and no user holds. created says whether this call made it, which is what
// decides whether an uninstall may remove it.
func PickGID(sys System) (gid int, created bool, err error) {
	if out, err := sys.Run("dscl", ".", "-read", "/Groups/"+GroupName, "PrimaryGroupID"); err == nil {
		f := strings.Fields(string(out))
		if len(f) == 2 {
			if n, err := strconv.Atoi(f[1]); err == nil {
				return n, false, nil
			}
		}
		return 0, false, errors.New("group " + GroupName + " exists but has no readable PrimaryGroupID")
	}
	taken := map[int]bool{}
	for _, list := range [][]string{{"/Groups", "PrimaryGroupID"}, {"/Users", "UniqueID"}} {
		out, err := sys.Run("dscl", ".", "-list", list[0], list[1])
		if err != nil {
			return 0, false, err
		}
		for _, line := range strings.Split(string(out), "\n") {
			f := strings.Fields(line)
			if len(f) >= 2 {
				if n, err := strconv.Atoi(f[len(f)-1]); err == nil {
					taken[n] = true
				}
			}
		}
	}
	for _, r := range gidRanges {
		for id := r[0]; id <= r[1]; id++ {
			if taken[id] {
				continue
			}
			path := "/Groups/" + GroupName
			for _, attrs := range [][]string{nil, {"PrimaryGroupID", strconv.Itoa(id)},
				{"RealName", "Noctis gateway"}, {"Password", "*"}} {
				if _, err := sys.Run("dscl", append([]string{".", "-create", path}, attrs...)...); err != nil {
					return 0, false, err
				}
			}
			return id, true, nil
		}
	}
	return 0, false, errors.New("no free gid in 300-499 for the " + GroupName + " group")
}
