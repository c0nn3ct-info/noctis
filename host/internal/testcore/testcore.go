// Package testcore is the fake proxy core the tests run instead of a real one.
//
// A test binary that imports it can double as the core under test: started
// with NOCTIS_FAKE_CORE=1 it reads the config it was pointed at, listens on
// every port the config names, answers a SOCKS5 greeting, prints a line and
// waits for a signal. NOCTIS_FAKE_MODE bends it: exit-early, no-listen,
// ignore-term, exit-after-ready, chatty.
package testcore

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"
)

// Main is the fake core's entry point. Returns the exit code.
func Main(args []string) int {
	if len(args) > 0 && (args[0] == "version" || args[0] == "-v") {
		if banner, ok := scriptBanner(); ok {
			fmt.Println(banner) // the answer Script's shell wrapper gives on unix
			return 0
		}
		fmt.Println("fake core version 1.13.21")
		return 0
	}
	cfgPath := ""
	for i, a := range args {
		if (a == "-c" || a == "-f") && i+1 < len(args) {
			cfgPath = args[i+1]
		}
	}
	mode := os.Getenv("NOCTIS_FAKE_MODE")
	if mode == "exit-early" {
		fmt.Fprintln(os.Stderr, "FATAL[0000] fake core refuses to start")
		return 3
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "no config:", err)
		return 2
	}
	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		if err := yaml.Unmarshal(data, &doc); err != nil {
			fmt.Fprintln(os.Stderr, "bad config:", err)
			return 2
		}
	}
	var listeners []net.Listener
	if mode != "no-listen" {
		for _, port := range ports(doc) {
			l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
			if err != nil {
				fmt.Fprintln(os.Stderr, "listen:", err)
				return 4
			}
			listeners = append(listeners, l)
			go serveSOCKS(l)
		}
	}
	fmt.Println("INFO fake core up")
	fmt.Fprint(os.Stdout, "partial line without newline")
	if mode == "chatty" {
		for i := 0; i < 400; i++ {
			fmt.Printf("INFO chatter %d \x1b[31mred\x1b[0m\n", i)
		}
	}
	if mode == "exit-after-ready" {
		time.Sleep(300 * time.Millisecond)
		fmt.Fprintln(os.Stderr, "FATAL fake core died")
		return 7
	}
	// A test run killed from outside (a timeout, Ctrl+C) cannot stop its cores,
	// and one waiting for a signal would live on: on unix the parent's death
	// reparents the core (to init, or to a subreaper), so a parent pid of 1 or
	// one that changed ends it. Windows keeps the old parent pid, so there this
	// never fires.
	parent := os.Getppid()
	go func() {
		for range time.Tick(200 * time.Millisecond) {
			if p := os.Getppid(); p == 1 || p != parent {
				os.Exit(0)
			}
		}
	}()
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, os.Interrupt)
	for {
		<-sigs
		if mode == "ignore-term" {
			continue
		}
		fmt.Println("INFO fake core stopping")
		for _, l := range listeners {
			l.Close()
		}
		return 0
	}
}

// ports walks a decoded config for listen_port / port numbers under inbounds
// or listeners.
func ports(doc any) []int {
	var out []int
	root, _ := doc.(map[string]any)
	for _, key := range []string{"inbounds", "listeners"} {
		arr, _ := root[key].([]any)
		for _, e := range arr {
			m, _ := e.(map[string]any)
			for _, pk := range []string{"listen_port", "port"} {
				switch v := m[pk].(type) {
				case float64:
					if v > 0 {
						out = append(out, int(v))
					}
				case int:
					if v > 0 {
						out = append(out, v)
					}
				}
			}
		}
	}
	return out
}

func serveSOCKS(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(time.Second))
			var greeting [3]byte
			if _, err := c.Read(greeting[:]); err == nil && greeting[0] == 0x05 {
				_, _ = c.Write([]byte{0x05, 0x00})
			}
		}(c)
	}
}

// Script makes a fake core at path that answers `version` with banner and
// otherwise runs the given binary (a test binary whose TestMain calls Main when
// IsFake) as the fake core. On unix it is a shell wrapper. Windows runs no
// script as a program: there path+".exe" (Exe(path), the name a lookup of path
// finds) is a hard link to a copy of the binary, with the banner in a file
// beside it that marks it as a fake. Not a link to the binary itself: Windows
// refuses to delete any name of an image a process runs, and the test binary
// runs until every test's temp dir is gone. Cleanup removes the copy.
func Script(path, banner, binary string) error {
	if runtime.GOOS != "windows" {
		script := fmt.Sprintf("#!/bin/sh\ncase \"$1\" in\nversion|-v) echo %q; exit 0;;\nesac\nNOCTIS_FAKE_CORE=1 exec %q \"$@\"\n", banner, binary)
		return os.WriteFile(path, []byte(script), 0o755)
	}
	exe := Exe(path)
	if _, err := os.Stat(exe); err != nil { // a second Script only changes the banner
		master, err := masterCopy(binary)
		if err != nil {
			return err
		}
		if err := os.Link(master, exe); err != nil {
			if err := copyFile(master, exe); err != nil {
				return err
			}
		}
	}
	return os.WriteFile(exe+bannerSuffix, []byte(banner), 0o600)
}

// masters are the copies Script links to, one per binary, in one directory of
// this process's.
var masters struct {
	sync.Mutex
	dir    string
	copies map[string]string
}

func masterCopy(binary string) (string, error) {
	masters.Lock()
	defer masters.Unlock()
	if p, ok := masters.copies[binary]; ok {
		return p, nil
	}
	if masters.dir == "" {
		dir, err := os.MkdirTemp("", "noctis-fake-core-")
		if err != nil {
			return "", err
		}
		masters.dir, masters.copies = dir, map[string]string{}
	}
	p := filepath.Join(masters.dir, strconv.Itoa(len(masters.copies))+".exe")
	if err := copyFile(binary, p); err != nil {
		return "", err
	}
	masters.copies[binary] = p
	return p, nil
}

// Cleanup removes the copies Script made, best-effort: a fake core still
// running keeps its image. TestMain calls it once every test is done.
func Cleanup() {
	masters.Lock()
	defer masters.Unlock()
	if masters.dir != "" {
		_ = os.RemoveAll(masters.dir)
		masters.dir, masters.copies = "", nil
	}
}

// Exe is the file Script makes for path: path itself, path+".exe" on Windows.
func Exe(path string) string {
	if runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(path), ".exe") {
		return path + ".exe"
	}
	return path
}

// bannerSuffix names the file beside a Windows fake core that holds its
// version banner.
const bannerSuffix = ".fake-banner"

// IsFake says whether this process is to be a fake core: started with
// NOCTIS_FAKE_CORE=1, or a binary Script linked with its banner beside it.
func IsFake() bool {
	if os.Getenv("NOCTIS_FAKE_CORE") == "1" {
		return true
	}
	_, ok := scriptBanner()
	return ok
}

func scriptBanner() (string, bool) {
	exe, err := os.Executable()
	if err != nil {
		return "", false
	}
	b, err := os.ReadFile(exe + bannerSuffix)
	return string(b), err == nil
}

func copyFile(from, to string) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return err
	}
	return dst.Close()
}
