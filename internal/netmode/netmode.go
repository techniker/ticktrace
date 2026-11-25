// Package netmode detects whether the process sees the host's physical
// network interface (kernel packet timestamps intact) or an isolated
// virtual one such as a Docker bridge veth.
package netmode

import (
	"bufio"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
)

// Mode is the detected network mode.
type Mode int

const (
	Unknown Mode = iota
	Host
	Isolated
)

func (m Mode) String() string {
	switch m {
	case Host:
		return "host"
	case Isolated:
		return "isolated"
	default:
		return "unknown"
	}
}

const rtfUp = 0x1

// Detect finds the default-route interface in the IPv4 main table
// (proc/net/route of fsys) and classifies it by driver. It is the fallback
// of Env.Detect, which asks the kernel for the egress interface first.
func Detect(fsys fs.FS, driverOf func(ifname string) (string, error)) (Mode, string, error) {
	f, err := fsys.Open("proc/net/route")
	if err != nil {
		return Unknown, "", fmt.Errorf("netmode: open route table: %w", err)
	}
	defer f.Close()

	var best string
	bestMetric := -1
	sc := bufio.NewScanner(f)
	sc.Scan() // header
	for sc.Scan() {
		c := strings.Fields(sc.Text())
		if len(c) < 8 || c[1] != "00000000" || c[7] != "00000000" {
			continue
		}
		flags, err := strconv.ParseUint(c[3], 16, 32)
		if err != nil || flags&rtfUp == 0 {
			continue
		}
		metric, err := strconv.Atoi(c[6])
		if err != nil {
			continue
		}
		if bestMetric < 0 || metric < bestMetric {
			best, bestMetric = c[0], metric
		}
	}
	if err := sc.Err(); err != nil {
		return Unknown, "", fmt.Errorf("netmode: read route table: %w", err)
	}
	if best == "" {
		return Unknown, "", nil
	}
	return classify(best, driverOf)
}

// classify maps an interface's driver to a mode.
func classify(ifname string, driverOf func(string) (string, error)) (Mode, string, error) {
	drv, err := driverOf(ifname)
	if err != nil {
		return Unknown, ifname, err
	}
	switch drv {
	case "": // no driver reported: cannot prove host mode
		return Unknown, ifname, nil
	case "veth", "macvlan", "ipvlan":
		return Isolated, ifname, nil
	default:
		return Host, ifname, nil
	}
}
