package main

import (
	"fmt"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"noctis/internal/privileged"
)

// ownerList collects a repeatable --owner. Several owners are allowed because a
// machine can have more than one person on it; each is named, and nobody else
// is trusted. An owner is a uid on unix and a SID on Windows, the identity each
// OS hands the service about a connected peer; each is kept in its canonical
// form, so authorizing is a comparison of strings.
type ownerList []string

// ownerGOOS is the OS whose owner rules apply; a seam so a test covers both.
var ownerGOOS = runtime.GOOS

func (o *ownerList) String() string { return fmt.Sprint([]string(*o)) }

func (o *ownerList) Set(v string) error {
	c, err := parseOwner(ownerGOOS, v)
	if err != nil {
		return err
	}
	*o = append(*o, c)
	return nil
}

// sidSyntax is the literal S-1-… form. It is required before the OS's own
// parser runs, because that parser also takes SDDL abbreviations like BA, and
// an owner named by a group alias would hand the scope to everyone in it.
var sidSyntax = regexp.MustCompile(`^S-1-[0-9]+(-[0-9]+)+$`)

// parseOwner reads one --owner in goos's form and returns it canonical.
func parseOwner(goos, v string) (string, error) {
	v = strings.TrimSpace(v)
	if goos == "windows" {
		if !sidSyntax.MatchString(v) {
			return "", fmt.Errorf("owner %q is not a SID (S-1-…)", v)
		}
		c, err := canonicalSID(v)
		if err != nil {
			return "", fmt.Errorf("owner %q is not a SID: %v", v, err)
		}
		return c, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return "", fmt.Errorf("owner %q is not a uid", v)
	}
	return strconv.Itoa(n), nil
}

// uids is the list in the unix form, for the launchd and systemd definitions,
// which name owners by uid.
func (o ownerList) uids() ([]int, error) {
	out := make([]int, 0, len(o))
	for _, v := range o {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("owner %q is not a uid; launchd and systemd definitions name owners by uid", v)
		}
		out = append(out, n)
	}
	return out, nil
}

// ownerOf authorizes the machine's own administrator and each named owner, and
// nobody else. On unix that is root and the listed uids. On Windows it is
// LocalSystem, an elevated Administrator — the analogue of root, who holds the
// machine already — and the listed SIDs.
func ownerOf(owners ownerList) privileged.Authorizer {
	if ownerGOOS == "windows" {
		return func(p privileged.Peer) error {
			if p.System || p.Admin {
				return nil
			}
			for _, o := range owners {
				if p.SID != "" && strings.EqualFold(p.SID, o) {
					return nil
				}
			}
			return fmt.Errorf("%s is not an owner of this machine's noctis scope", p.SID)
		}
	}
	return func(p privileged.Peer) error {
		if p.UID == 0 {
			return nil
		}
		if p.UID > 0 {
			uid := strconv.Itoa(p.UID)
			for _, o := range owners {
				if uid == o {
					return nil
				}
			}
		}
		return fmt.Errorf("uid %d is not an owner of this machine's noctis scope", p.UID)
	}
}
