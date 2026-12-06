// Package keepalive implements the Oracle idle-reclaim CPU keeper ("pi").
// It computes digits of pi using the BBP (Bailey–Borwein–Plouffe) formula
// and uses them to keep the system CPU usage around a target percentage.
package keepalive

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	defaultTargetPct = 25.0
	sliceMs          = 100 // work/sleep slice in milliseconds
	logInterval      = 10 * time.Minute
)

// Runner runs the keepalive loop.
type Runner struct {
	targetPct float64
	log       *slog.Logger
}

// New creates a new keepalive Runner.
func New(targetPct float64, log *slog.Logger) *Runner {
	if targetPct <= 0 {
		targetPct = defaultTargetPct
	}
	return &Runner{targetPct: targetPct, log: log}
}

// Run runs the keepalive loop until ctx is done.
func (r *Runner) Run(ctx context.Context) {
	r.log.Info("keepalive started", "target_pct", r.targetPct)

	var digitsComputed int64
	lastLog := time.Now()
	var totalWorkMs, totalSleepMs float64

	// BBP digit computer state
	var bbpN float64 = 0

	for {
		select {
		case <-ctx.Done():
			r.log.Info("keepalive stopping")
			return
		default:
		}

		// Read current CPU usage from /proc/stat
		cpuPct, err := readCPUUsage()
		if err != nil {
			// Not on Linux (dev env); just sleep
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			continue
		}

		if cpuPct < r.targetPct {
			// System load is below target: do work
			workStart := time.Now()
			deadline := workStart.Add(time.Duration(sliceMs) * time.Millisecond)
			for time.Now().Before(deadline) {
				// Compute BBP digit
				_ = bbpDigit(bbpN)
				bbpN++
				digitsComputed++
			}
			totalWorkMs += float64(time.Since(workStart).Milliseconds())
		} else {
			// Real load covers it: sleep
			sleepStart := time.Now()
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(sliceMs) * time.Millisecond):
			}
			totalSleepMs += float64(time.Since(sleepStart).Milliseconds())
		}

		// Log every 10 minutes
		if time.Since(lastLog) >= logInterval {
			totalMs := totalWorkMs + totalSleepMs
			avgWorkPct := 0.0
			if totalMs > 0 {
				avgWorkPct = totalWorkMs / totalMs * 100
			}
			r.log.Info("keepalive status",
				"digits_computed", digitsComputed,
				"avg_work_pct", fmt.Sprintf("%.1f%%", avgWorkPct),
				"cpu_pct", fmt.Sprintf("%.1f%%", cpuPct),
			)
			lastLog = time.Now()
			totalWorkMs = 0
			totalSleepMs = 0
		}
	}
}

// readCPUUsage reads /proc/stat and returns the total CPU usage percentage
// (including steal) over a 1-second window.
func readCPUUsage() (float64, error) {
	s1, err := readProcStat()
	if err != nil {
		return 0, err
	}
	time.Sleep(100 * time.Millisecond)
	s2, err := readProcStat()
	if err != nil {
		return 0, err
	}

	total1 := s1.total()
	total2 := s2.total()
	idle1 := s1.idle + s1.iowait
	idle2 := s2.idle + s2.iowait

	dtotal := total2 - total1
	didle := idle2 - idle1

	if dtotal == 0 {
		return 0, nil
	}
	return (1.0 - float64(didle)/float64(dtotal)) * 100, nil
}

type procStat struct {
	user, nice, system, idle, iowait, irq, softirq, steal, guest, guestnice int64
}

func (s procStat) total() int64 {
	return s.user + s.nice + s.system + s.idle + s.iowait + s.irq + s.softirq + s.steal + s.guest + s.guestnice
}

func readProcStat() (procStat, error) {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return procStat{}, err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			return procStat{}, fmt.Errorf("unexpected /proc/stat format")
		}
		var s procStat
		vals := []*int64{&s.user, &s.nice, &s.system, &s.idle, &s.iowait,
			&s.irq, &s.softirq, &s.steal, &s.guest, &s.guestnice}
		for i, v := range vals {
			if i+1 < len(fields) {
				*v, _ = strconv.ParseInt(fields[i+1], 10, 64)
			}
		}
		return s, nil
	}
	return procStat{}, fmt.Errorf("cpu line not found in /proc/stat")
}

// bbpDigit computes the n-th hexadecimal digit of pi using the BBP formula.
// This is the CPU work we use to keep load up.
func bbpDigit(n float64) float64 {
	sum := 0.0
	for k := float64(0); k <= n+100; k++ {
		kf := k
		term := (4.0/bbpMod(1, 8*kf+1, n) -
			2.0/bbpMod(1, 8*kf+4, n) -
			1.0/bbpMod(1, 8*kf+5, n) -
			1.0/bbpMod(1, 8*kf+6, n)) / math.Pow(16, k-n)
		sum += term
		sum -= math.Floor(sum)
	}
	return sum
}

// bbpMod computes 16^p mod m using fast exponentiation.
func bbpMod(base, exp, mod float64) float64 {
	if mod == 1 {
		return 0
	}
	result := 1.0
	base = math.Mod(base, mod)
	for exp > 0 {
		if math.Mod(exp, 2) == 1 {
			result = math.Mod(result*base, mod)
		}
		exp = math.Floor(exp / 2)
		base = math.Mod(base*base, mod)
	}
	return result
}
