package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// RunOpts — параметры запуска с наблюдением за «зависанием».
type RunOpts struct {
	// IdleLimit: сколько секунд без активности (вывод, процессор, диск) допустимо до принудительной остановки. 0 — выкл.
	IdleLimit time.Duration
	HardLimit time.Duration // абсолютный предел времени (по умолчанию 1 час)
	// Sample возвращает суммарное время процессора (мс) и объём ввода-вывода (байт) дерева процессов.
	Sample      func(pid int) (cpuMs, ioBytes uint64)
	SampleEvery time.Duration // по умолчанию 5 с
}

// RunResult — итог запуска.
type RunResult struct {
	Code      int
	Cancelled bool
	Idle      bool // остановлено из-за отсутствия активности
	TimedOut  bool
	Err       error
}

func (r RunResult) OK() bool {
	return r.Err == nil && !r.Cancelled && !r.Idle && !r.TimedOut && r.Code == 0
}

func scanLines(data []byte, atEOF bool) (int, []byte, error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	for i, b := range data {
		if b == '\n' || b == '\r' {
			adv := i + 1
			if b == '\r' && i+1 < len(data) && data[i+1] == '\n' {
				adv++
			}
			return adv, data[:i], nil
		}
	}
	if atEOF {
		return len(data), data, nil
	}
	return 0, nil, nil
}

func noisyLine(s string) bool {
	return s == "" || strings.ContainsAny(s, "█▒") || s == "-" || s == `\` || s == "|" || s == "/"
}

// streamCmd запускает команду, построчно передаёт вывод в log и следит за зависанием.
func streamCmd(ctx context.Context, cmd []string, log func(string), o RunOpts) RunResult {
	if o.HardLimit == 0 {
		o.HardLimit = time.Hour
	}
	if o.SampleEvery == 0 {
		o.SampleEvery = 5 * time.Second
	}
	c := exec.Command(cmd[0], cmd[1:]...)
	prepCmd(c)
	pr, pw, err := os.Pipe()
	if err != nil {
		return RunResult{Code: -1, Err: err}
	}
	c.Stdout, c.Stderr = pw, pw
	if err := c.Start(); err != nil {
		pw.Close()
		pr.Close()
		log("   ❌ " + err.Error())
		return RunResult{Code: -1, Err: err}
	}
	pw.Close() // своя копия дескриптора больше не нужна
	pid := c.Process.Pid

	lines := make(chan string, 512)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		sc.Split(scanLines)
		for sc.Scan() {
			lines <- strings.ToValidUTF8(sc.Text(), "\ufffd")
		}
	}()
	waited := make(chan error, 1)
	go func() { waited <- c.Wait() }()

	res := RunResult{}
	start := time.Now()
	lastAct := start
	warned := false
	prev := ""
	var prevCPU, prevIO uint64
	haveBase := false
	lastSample := time.Time{}
	handle := func(s string) {
		s = strings.TrimSpace(s)
		lastAct, warned = time.Now(), false
		if noisyLine(s) || s == prev {
			return
		}
		prev = s
		log("   " + s)
	}
	kill := func() {
		killTree(pid)
		select {
		case <-waited:
		case <-time.After(5 * time.Second):
		}
	}
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	exited := false
loop:
	for {
		select {
		case s, ok := <-lines:
			if !ok {
				lines = nil
				if exited {
					break loop
				}
				continue
			}
			handle(s)
		case werr := <-waited:
			exited = true
			waited = nil
			if ee, ok := werr.(*exec.ExitError); ok {
				res.Code = ee.ExitCode()
			}
			// дочитываем «хвост» вывода (но не ждём вечно: потомки могут держать канал)
			deadline := time.After(1500 * time.Millisecond)
		drain:
			for lines != nil {
				select {
				case s, ok := <-lines:
					if !ok {
						break drain
					}
					handle(s)
				case <-deadline:
					break drain
				}
			}
			break loop
		case <-ctx.Done():
			res.Cancelled = true
			kill()
			break loop
		case now := <-tick.C:
			if o.Sample != nil && now.Sub(lastSample) >= o.SampleEvery {
				lastSample = now
				cpu, io := o.Sample(pid)
				if haveBase && (absDiff(cpu, prevCPU) >= 50 || absDiff(io, prevIO) >= 64*1024) {
					lastAct, warned = now, false
				}
				prevCPU, prevIO, haveBase = cpu, io, true
			}
			idle := now.Sub(lastAct)
			if o.IdleLimit > 0 {
				if !warned && idle > o.IdleLimit/2 {
					warned = true
					log(fmt.Sprintf("   ⏳ Нет активности уже %d с. Если ничего не изменится, через %d с процесс будет остановлен.",
						int(idle.Seconds()), int((o.IdleLimit - idle).Seconds())))
				}
				if idle > o.IdleLimit {
					res.Idle = true
					log(fmt.Sprintf("   ⏱ Нет активности %d с — установщик завис, процесс принудительно остановлен.", int(idle.Seconds())))
					kill()
					break loop
				}
			}
			if now.Sub(start) > o.HardLimit {
				res.TimedOut = true
				log("   ⏱ Превышено предельное время — процесс остановлен.")
				kill()
				break loop
			}
		}
	}
	pr.Close()
	return res
}

func absDiff(a, b uint64) uint64 {
	if a > b {
		return a - b
	}
	return b - a
}
