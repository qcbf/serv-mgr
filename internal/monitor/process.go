package monitor

import (
	"bytes"
	"os"
	"strconv"
)

type processCounters struct {
	start, ticks, read, write int64
	canReadIO                 bool
}

func parseProcess(pid int, stat, io []byte) (process, processCounters, bool) {
	var p process
	var c processCounters
	// comm can contain spaces and closing parentheses. The fields after the
	// final ')' are numeric except for the one-byte process state.
	i, j := bytes.IndexByte(stat, '('), bytes.LastIndexByte(stat, ')')
	if i < 0 || j <= i {
		return p, c, false
	}
	field := 3
	for value := range bytes.FieldsSeq(stat[j+1:]) {
		switch field {
		case 14, 15:
			c.ticks += number(string(value))
		case 22:
			c.start = number(string(value))
		case 24:
			p.RSS = max(0, number(string(value))) * int64(os.Getpagesize())
		}
		field++
		if field > 24 {
			break
		}
	}
	if field <= 24 {
		return p, c, false
	}
	p.PID, p.Name = pid, string(stat[i+1:j])
	for line := range bytes.Lines(io) {
		if v, ok := bytes.CutPrefix(line, []byte("read_bytes:")); ok {
			c.read = number(string(bytes.TrimSpace(v)))
		} else if v, ok := bytes.CutPrefix(line, []byte("write_bytes:")); ok {
			c.write, c.canReadIO = number(string(bytes.TrimSpace(v))), true
		}
	}
	return p, c, true
}

// Insert only into the top five, without allocating or sorting a process list.
func rank(list []process, p process, weight func(process) float64) []process {
	w := weight(p)
	if w <= 0 {
		return list
	}
	i := 0
	for ; i < len(list); i++ {
		v := weight(list[i])
		if w > v || (w == v && p.PID < list[i].PID) {
			break
		}
	}
	if i >= 5 {
		return list
	}
	if len(list) < 5 {
		list = append(list, process{})
	}
	copy(list[i+1:], list[i:])
	list[i] = p
	return list
}

// Both the first 24 fields of stat and all of io fit in a KiB. Reusing the
// same two scratch buffers avoids allocating a pair of byte slices per PID.
func readProcessFile(path string, buf []byte) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	n, _ := f.Read(buf)
	f.Close()
	return buf[:n]
}

func (c *collector) processes(ts, duration int64, elapsed float64) snapshot {
	result := live(ts)
	dir, err := os.Open(c.proc)
	if err != nil {
		return result
	}
	defer dir.Close()
	if c.next == nil {
		c.next = make(map[int]processCounters, len(c.prev))
	}
	clear(c.next)
	var statBuf, ioBuf [1024]byte
	for {
		names, err := dir.Readdirnames(128)
		for _, name := range names {
			if name[0] < '1' || name[0] > '9' {
				continue
			}
			pid, err := strconv.Atoi(name)
			if err != nil {
				continue
			}
			base := c.proc + "/" + name
			stat := readProcessFile(base+"/stat", statBuf[:])
			if len(stat) == 0 {
				continue
			} // May exit during the scan.
			io := readProcessFile(base+"/io", ioBuf[:])
			p, curr, ok := parseProcess(pid, stat, io)
			if !ok {
				continue
			}
			c.next[pid] = curr
			prev, exists := c.prev[pid]
			sameProcess := exists && prev.start == curr.start
			bornSinceSample := c.lastUptimeTicks > 0 && curr.start >= c.lastUptimeTicks
			if sameProcess || bornSinceSample {
				if !sameProcess {
					prev = processCounters{canReadIO: true}
				}
				p.CPU = percent(curr.ticks-prev.ticks, duration)
				if curr.canReadIO && prev.canReadIO {
					p.Read = rate(curr.read-prev.read, elapsed)
					p.Write = rate(curr.write-prev.write, elapsed)
				}
			}
			result.CPU = rank(result.CPU, p, func(p process) float64 { return p.CPU })
			result.Memory = rank(result.Memory, p, func(p process) float64 { return float64(p.RSS) })
			result.IO = rank(result.IO, p, func(p process) float64 { return float64(p.Read + p.Write) })
		}
		if err != nil {
			break
		}
	}
	c.prev, c.next = c.next, c.prev
	return result
}
