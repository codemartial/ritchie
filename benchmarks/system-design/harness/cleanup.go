package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// endGroup ends what remains of a process group after its leader has
// exited: SIGTERM, two seconds' grace, then SIGKILL.
func endGroup(pgid int) {
	if pgid <= 1 || syscall.Kill(-pgid, syscall.SIGTERM) != nil {
		return // no member left
	}
	for range 20 {
		time.Sleep(100 * time.Millisecond)
		if syscall.Kill(-pgid, 0) != nil {
			return
		}
	}
	syscall.Kill(-pgid, syscall.SIGKILL)
}

// sweep ends the processes left behind under dir, those whose working
// directory or command line lies in it, and describes them for the log.
// It catches what left the session's process group, such as a server a
// coder detached.
func sweep(dir string) []string {
	dir = filepath.Clean(dir)
	if len(dir) < 8 {
		return nil // not a track's directory
	}
	dirs := []string{dir}
	if real, err := filepath.EvalSymlinks(dir); err == nil && real != dir {
		dirs = append(dirs, real) // lsof reports resolved paths
	}
	under := func(s string) bool {
		for _, d := range dirs {
			if s == d || strings.HasPrefix(s, d+"/") {
				return true
			}
		}
		return false
	}
	spare := map[int]bool{1: true}
	for p := os.Getpid(); p > 1; p = parent(p) {
		spare[p] = true
	}
	found := map[int]string{}
	if out, err := exec.Command("lsof", "-nP", "-d", "cwd", "-F", "pn").Output(); err == nil {
		pid := 0
		for line := range strings.Lines(string(out)) {
			line = strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(line, "p"):
				pid, _ = strconv.Atoi(line[1:])
			case strings.HasPrefix(line, "n") && under(line[1:]) && !spare[pid]:
				found[pid] = "cwd " + line[1:]
			}
		}
	}
	if out, err := exec.Command("ps", "-Ao", "pid=,command=").Output(); err == nil {
		sc := bufio.NewScanner(bytes.NewReader(out))
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			f := strings.Fields(sc.Text())
			if len(f) < 2 {
				continue
			}
			pid, _ := strconv.Atoi(f[0])
			cmd := strings.Join(f[1:], " ")
			for _, d := range dirs {
				if !spare[pid] && (strings.Contains(cmd, d+"/") || strings.Contains(cmd, d+" ") || strings.HasSuffix(cmd, d)) {
					found[pid] = cmd
				}
			}
		}
	}
	if len(found) == 0 {
		return nil
	}
	var desc []string
	for pid, what := range found {
		syscall.Kill(pid, syscall.SIGTERM)
		desc = append(desc, fmt.Sprintf("%d %.120s", pid, what))
	}
	time.Sleep(2 * time.Second)
	for pid := range found {
		syscall.Kill(pid, syscall.SIGKILL)
	}
	return desc
}

func parent(pid int) int {
	out, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0
	}
	p, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return p
}

// tidy sweeps dir after a session and logs what it ended.
func tidy(what, dir string) {
	if ended := sweep(dir); len(ended) > 0 {
		log.Printf("%s: cleanup ended %d leftover processes: %s", what, len(ended), strings.Join(ended, "; "))
	}
}

// monitor samples the machine every minute into runs/<plan>-resources.log
// and holds new sessions while memory, swap, or disk run short.
func monitor(ctx context.Context, c *Config, pl *Plan, g *gate) {
	f, err := os.OpenFile(filepath.Join(c.Root, "runs", pl.Name+"-resources.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		log.Printf("monitor: %v", err)
		return
	}
	defer f.Close()
	fmt.Fprintln(f, "# time\tmem_free_pct\tswap_used_mb\tload1\tdisk_free_gb\tclaude_procs\tall_procs")
	for {
		s := sample(c)
		fmt.Fprintf(f, "%s\t%d\t%.0f\t%.2f\t%.1f\t%d\t%d\n", time.Now().Format(time.DateTime), s.memFree, s.swapMB, s.load1, s.diskGB, s.claude, s.procs)
		var why []string
		if s.memFree >= 0 && s.memFree < 15 {
			why = append(why, fmt.Sprintf("memory free %d%%", s.memFree))
		}
		if s.swapMB > 3072 {
			why = append(why, fmt.Sprintf("swap %.0f MB", s.swapMB))
		}
		if s.diskGB >= 0 && s.diskGB < 15 {
			why = append(why, fmt.Sprintf("disk free %.1f GB", s.diskGB))
		}
		if len(why) > 0 {
			g.hold(time.Now().Add(2*time.Minute), strings.Join(why, ", "))
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}

type resources struct {
	memFree       int // percent, -1 when unknown
	swapMB, load1 float64
	diskGB        float64
	claude, procs int
}

func sample(c *Config) resources {
	s := resources{memFree: -1, diskGB: -1}
	if out, err := exec.Command("memory_pressure").Output(); err == nil {
		for line := range strings.Lines(string(out)) {
			if i := strings.Index(line, "free percentage:"); i >= 0 {
				s.memFree, _ = strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(line[i+16:]), "%"))
			}
		}
	}
	if out, err := exec.Command("sysctl", "-n", "vm.swapusage").Output(); err == nil {
		if f := strings.Fields(string(out)); len(f) >= 6 {
			s.swapMB, _ = strconv.ParseFloat(strings.TrimSuffix(f[5], "M"), 64)
		}
	}
	if out, err := exec.Command("sysctl", "-n", "vm.loadavg").Output(); err == nil {
		if f := strings.Fields(strings.Trim(string(out), "{} \n")); len(f) > 0 {
			s.load1, _ = strconv.ParseFloat(f[0], 64)
		}
	}
	var st syscall.Statfs_t
	if syscall.Statfs(c.Work, &st) == nil {
		s.diskGB = float64(st.Bavail) * float64(st.Bsize) / (1 << 30)
	}
	if out, err := exec.Command("ps", "-Ao", "comm=").Output(); err == nil {
		for line := range strings.Lines(string(out)) {
			s.procs++
			if strings.Contains(line, "claude") {
				s.claude++
			}
		}
	}
	return s
}
