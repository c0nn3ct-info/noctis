package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
)

// BrokerArgs is the command line the service runs with: what the plist says,
// and what a recovery needs to act as that service did.
type BrokerArgs struct {
	Program, Endpoint, State string
	Owners                   []string // uids on unix, SIDs on Windows
	GID                      int
	CaptureUID               int
	Core, Digest             string
}

// ReadPlistArgs reads the arguments an installed plist starts the service with.
func ReadPlistArgs(sys System, plist string) (BrokerArgs, error) {
	out, err := sys.Run("plutil", "-extract", "ProgramArguments", "json", "-o", "-", plist)
	if err != nil {
		return BrokerArgs{}, err
	}
	var argv []string
	if err := json.Unmarshal(out, &argv); err != nil {
		return BrokerArgs{}, fmt.Errorf("the service's ProgramArguments are not a list: %w", err)
	}
	if len(argv) == 0 {
		return BrokerArgs{}, errors.New("the service's ProgramArguments are empty")
	}
	return parseBrokerArgv(argv)
}

// parseBrokerArgv reads the broker's own flags from a full argv, program first;
// the plist, the systemd unit and the Windows service carry the same command line.
func parseBrokerArgv(argv []string) (BrokerArgs, error) {
	if len(argv) == 0 {
		return BrokerArgs{}, errors.New("the service's command line is empty")
	}
	a := BrokerArgs{Program: argv[0]}
	for i := 1; i < len(argv); i += 2 {
		if i+1 >= len(argv) {
			return BrokerArgs{}, fmt.Errorf("%s has no value", argv[i])
		}
		v := argv[i+1]
		switch argv[i] {
		case "--endpoint":
			a.Endpoint = v
		case "--state":
			a.State = v
		case "--capture-core":
			a.Core = v
		case "--capture-digest":
			a.Digest = v
		case "--owner":
			if !validOwner(v) {
				return BrokerArgs{}, fmt.Errorf("--owner %q is neither a uid nor a SID", v)
			}
			a.Owners = append(a.Owners, v)
		case "--gateway-gid", "--capture-uid":
			n, err := strconv.Atoi(v)
			if err != nil {
				return BrokerArgs{}, fmt.Errorf("%s %q is not a number", argv[i], v)
			}
			if argv[i] == "--capture-uid" {
				a.CaptureUID = n
			} else {
				a.GID = n
			}
		default:
			return BrokerArgs{}, fmt.Errorf("unexpected argument %q", argv[i])
		}
	}
	return a, nil
}
