package netmode

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
)

// ErrNoEgress is returned by DetectEgress when the kernel offers no route
// to either probe address, or the chosen source address is on no interface.
var ErrNoEgress = errors.New("netmode: no egress interface found")

// Egress probe targets: globally routed anycast resolvers. Connecting a UDP
// socket only asks the kernel for a route and source address; no packet is
// sent. Port 123 keeps policy routing by destination port realistic.
const (
	egressV4 = "1.1.1.1:123"
	egressV6 = "[2606:4700:4700::1111]:123"
)

// Env bundles the system facilities Detect uses; tests substitute fakes.
type Env struct {
	Dial       func(network, addr string) (net.Conn, error)
	Interfaces func() ([]net.Interface, error)
	Addrs      func(net.Interface) ([]net.Addr, error)
	DriverOf   func(ifname string) (string, error)
	// FS holds proc/net/route for the fallback.
	FS fs.FS
}

// SystemEnv returns the production environment.
func SystemEnv() Env {
	return Env{
		Dial:       net.Dial,
		Interfaces: net.Interfaces,
		Addrs:      func(i net.Interface) ([]net.Addr, error) { return i.Addrs() },
		DriverOf:   EthtoolDriver,
		FS:         os.DirFS("/"),
	}
}

// Detect classifies the interface the kernel would send NTP traffic from.
// It asks the kernel for the egress interface (DetectEgress), which covers
// policy routing and IPv6-only hosts; if that finds none it falls back to
// the IPv4 main table in proc/net/route (Detect), and else reports Unknown.
func (e Env) Detect() (Mode, string, error) {
	m, ifn, err := DetectEgress(e.Dial, e.Interfaces, e.Addrs, e.DriverOf)
	if !errors.Is(err, ErrNoEgress) {
		return m, ifn, err
	}
	rm, rifn, rerr := Detect(e.FS, e.DriverOf)
	if rerr != nil {
		return rm, rifn, fmt.Errorf("%w; route table fallback: %w", err, rerr)
	}
	return rm, rifn, nil
}

// DetectEgress finds the egress interface by connecting UDP sockets (IPv4
// first, then IPv6) to fixed global addresses, mapping the local address
// the kernel chose to an interface, and classifying it by driver.
func DetectEgress(
	dial func(network, addr string) (net.Conn, error),
	ifaces func() ([]net.Interface, error),
	addrsOf func(net.Interface) ([]net.Addr, error),
	driverOf func(string) (string, error),
) (Mode, string, error) {
	for _, t := range []struct{ network, addr string }{{"udp4", egressV4}, {"udp6", egressV6}} {
		ip, err := localIP(dial, t.network, t.addr)
		if err != nil {
			continue
		}
		ifn, err := interfaceOf(ip, ifaces, addrsOf)
		if err != nil {
			return Unknown, "", err
		}
		if ifn == "" {
			continue
		}
		return classify(ifn, driverOf)
	}
	return Unknown, "", ErrNoEgress
}

func localIP(dial func(network, addr string) (net.Conn, error), network, addr string) (net.IP, error) {
	c, err := dial(network, addr)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	ua, ok := c.LocalAddr().(*net.UDPAddr)
	if !ok || ua.IP == nil || ua.IP.IsUnspecified() {
		return nil, fmt.Errorf("netmode: no local address for %s", addr)
	}
	return ua.IP, nil
}

// interfaceOf returns the name of the interface carrying ip, or "".
func interfaceOf(ip net.IP, ifaces func() ([]net.Interface, error), addrsOf func(net.Interface) ([]net.Addr, error)) (string, error) {
	list, err := ifaces()
	if err != nil {
		return "", fmt.Errorf("netmode: list interfaces: %w", err)
	}
	for _, i := range list {
		addrs, err := addrsOf(i)
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var aip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				aip = v.IP
			case *net.IPAddr:
				aip = v.IP
			}
			if aip != nil && aip.Equal(ip) {
				return i.Name, nil
			}
		}
	}
	return "", nil
}
