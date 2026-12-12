package activation_test

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
)

func runDepsFixture(mode string) int {
	mark := func(name string) int {
		if err := os.WriteFile(filepath.Join(os.Getenv("BIV_TEST_DEPS_MARK"), name), nil, 0o600); err != nil {
			return 1
		}
		return 0
	}
	say := func(line string) (net.Conn, error) {
		conn, err := net.Dial("unix", os.Getenv("BIV_TEST_DEPS_SOCKET"))
		if err != nil {
			return nil, err
		}
		_, err = fmt.Fprintln(conn, line)
		return conn, err
	}
	switch mode {
	case "flood":
		fmt.Println(`{"go":"ready"}`)
		chunk := strings.Repeat("installer output\n", 256)
		for written := 0; written < 1<<20; written += len(chunk) {
			if _, err := os.Stderr.WriteString(chunk); err != nil {
				return 1
			}
		}
		return mark("finished")
	case "term":
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, syscall.SIGTERM)
		if _, err := say("ready"); err != nil {
			return 1
		}
		<-stop
		return mark("stopped")
	case "orphan":
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), "BIV_TEST_DEPS_HELPER=hold")
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			return 1
		}
		conn, err := say("ready")
		if err != nil {
			return 1
		}
		_, _ = bufio.NewReader(conn).ReadString('\n')
		return 1
	case "check":
		if strings.Join(os.Args[3:], " ") != "deps fetch --json --check" {
			return 2
		}
		report := os.Getenv("BIV_TEST_DEPS_REPORT")
		fmt.Println(report)
		if strings.Contains(report, "unavailable") {
			return 1
		}
		return 0
	case "hold":
		conn, err := say("hold")
		if err != nil {
			return 1
		}
		_, _ = bufio.NewReader(conn).ReadString('\n')
		return 0
	}
	return 2
}
