package processes

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var ErrNotOwned = errors.New("the port is not held by a process this work started")

func PortHolder(ctx context.Context, port int, candidates []Record) (Record, error) {
	if port < 1 || port > 65535 {
		return Record{}, ErrInvalid
	}
	pids, err := listeners(ctx, port)
	if err != nil {
		return Record{}, err
	}
	if len(pids) == 0 {
		return Record{}, fmt.Errorf("nothing is listening on port %d", port)
	}
	var holder *Record
	for _, pid := range pids {
		group, err := syscall.Getpgid(pid)
		if err != nil {
			return Record{}, fmt.Errorf("port %d: listener %d: %w", port, pid, err)
		}
		i := slices.IndexFunc(candidates, func(r Record) bool { return r.State == Running && r.PID > 0 && r.PID == group })
		if i < 0 {
			return Record{}, fmt.Errorf("%w: port %d is held by process %d (group %d)", ErrNotOwned, port, pid, group)
		}
		if holder == nil {
			holder = &candidates[i]
		}
	}
	return *holder, nil
}

func listeners(ctx context.Context, port int) ([]int, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/lsof", "-nP", "-w", "-iTCP:"+strconv.Itoa(port), "-sTCP:LISTEN", "-Fp")
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LANG=C"}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && len(bytes.TrimSpace(out)) == 0 && stderr.Len() == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the listeners of port %d: %w %s", port, err, strings.TrimSpace(stderr.String()))
	}
	var pids []int
	lines := bufio.NewScanner(bytes.NewReader(out))
	for lines.Scan() {
		line := lines.Text()
		if !strings.HasPrefix(line, "p") {
			continue
		}
		pid, err := strconv.Atoi(line[1:])
		if err != nil || pid <= 0 {
			return nil, fmt.Errorf("read the listeners of port %d: unexpected lsof line %q", port, line)
		}
		if !slices.Contains(pids, pid) {
			pids = append(pids, pid)
		}
	}
	return pids, lines.Err()
}
