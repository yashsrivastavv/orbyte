package daemon

import (
	"bufio"
	"bytes"
	"context"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// paneLister is a runtime that can say which process runs each agent.
type paneLister interface {
	PanePIDs(ctx context.Context) (map[string]int, error)
}

// Stats is what the status bar shows beyond the agents themselves.
type Stats struct {
	// MemBytes is the memory used by the agents' processes and everything
	// they started (builds, test runs, servers), Core included.
	MemBytes  int64 `json:"memBytes"`
	Processes int   `json:"processes"`
}

type statsCache struct {
	mu  sync.Mutex
	at  time.Time
	val Stats
}

// statsEvery is how long one reading is reused: ps over every process is
// cheap, but not every few seconds for every open window.
const statsEvery = 10 * time.Second

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	s.stats.mu.Lock()
	defer s.stats.mu.Unlock()
	if time.Since(s.stats.at) > statsEvery {
		s.stats.val = s.readStats(r.Context())
		s.stats.at = time.Now()
	}
	writeJSON(w, 200, s.stats.val)
}

func (s *Server) readStats(ctx context.Context) Stats {
	pl, ok := s.Sessions.Runtime.(paneLister)
	if !ok {
		return Stats{}
	}
	panes, err := pl.PanePIDs(ctx)
	if err != nil || len(panes) == 0 {
		return Stats{}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-A", "-o", "pid=,ppid=,rss=").Output()
	if err != nil {
		return Stats{}
	}
	roots := make([]int, 0, len(panes))
	for _, pid := range panes {
		roots = append(roots, pid)
	}
	return treeMemory(out, roots)
}

// treeMemory sums the resident memory (ps rss, in KiB) of the given processes
// and all their descendants.
func treeMemory(ps []byte, roots []int) Stats {
	kids := map[int][]int{}
	rss := map[int]int64{}
	sc := bufio.NewScanner(bytes.NewReader(ps))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 3 {
			continue
		}
		pid, e1 := strconv.Atoi(f[0])
		ppid, e2 := strconv.Atoi(f[1])
		kb, e3 := strconv.ParseInt(f[2], 10, 64)
		if e1 != nil || e2 != nil || e3 != nil {
			continue
		}
		kids[ppid] = append(kids[ppid], pid)
		rss[pid] = kb
	}
	var st Stats
	seen := map[int]bool{}
	stack := append([]int(nil), roots...)
	for len(stack) > 0 {
		p := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[p] {
			continue
		}
		seen[p] = true
		if kb, ok := rss[p]; ok {
			st.MemBytes += kb * 1024
			st.Processes++
		}
		stack = append(stack, kids[p]...)
	}
	return st
}
