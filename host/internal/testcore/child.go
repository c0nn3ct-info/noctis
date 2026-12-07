package testcore

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// ChildArg, as a test binary's first argument, makes it one of the small
// programs Child runs: the commands `noctis run` tests start where /bin/sh,
// sleep and true are not there (Windows). A TestMain dispatches it before
// m.Run, as it does IsFake.
const ChildArg = "noctis-test-child"

// ChildCommand is the argv that runs prog as binary's Child.
func ChildCommand(binary, prog string, args ...string) []string {
	return append([]string{binary, ChildArg, prog}, args...)
}

// IsChild says whether this process was started by ChildCommand.
func IsChild() bool { return len(os.Args) > 1 && os.Args[1] == ChildArg }

// Child runs the program os.Args names after ChildArg and returns its exit
// code:
//
//	true                    exit 0
//	sleep SECONDS           sleep, exit 0
//	expand TEMPLATE CODE    print TEMPLATE with $VARs from the environment, exit CODE
func Child() int {
	args := os.Args[2:]
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "no child program")
		return 2
	}
	switch args[0] {
	case "true":
		return 0
	case "sleep":
		n, _ := strconv.Atoi(arg(args, 1))
		time.Sleep(time.Duration(n) * time.Second)
		return 0
	case "expand":
		fmt.Println(os.Expand(arg(args, 1), os.Getenv))
		code, _ := strconv.Atoi(arg(args, 2))
		return code
	}
	fmt.Fprintln(os.Stderr, "unknown child program", args[0])
	return 2
}

func arg(args []string, i int) string {
	if i < len(args) {
		return args[i]
	}
	return ""
}
