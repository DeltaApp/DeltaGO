package cluster

import (
	"net"
	"os"
	"strings"
)

// DetectAddr finds the address other instances can reach this one at, as
// "host:port". It needs no configuration:
//
//  1. the address of the interface the default route leaves through (a UDP
//     "connect" sends no packet; it only asks the kernel which source address
//     it would use). This is the container address in Docker and the LAN
//     address on a plain host, wherever the other instances are;
//  2. otherwise the first private IPv4 address of any interface;
//  3. otherwise the first non-loopback address, the host name, or localhost.
func DetectAddr(port string) string {
	return net.JoinHostPort(detectHost(), port)
}

func detectHost() string {
	if ip := routeSourceIP(); ip != nil {
		return ip.String()
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		if ip := pickIP(addrs); ip != nil {
			return ip.String()
		}
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return "localhost"
}

// routeSourceIP returns the local address used to reach the outside, without
// sending anything. The target only has to be routable (documentation range).
func routeSourceIP() net.IP {
	// (TEST-NET-1, RFC 5737) with discarded port 9 (discard) to avoid sending anything.
	// The kernel will pick a source address that is routable to
	conn, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return nil
	}
	defer conn.Close()
	if a, ok := conn.LocalAddr().(*net.UDPAddr); ok && usable(a.IP) {
		return a.IP
	}
	return nil
}

func usable(ip net.IP) bool {
	return ip != nil && !ip.IsLoopback() && !ip.IsUnspecified() && !ip.IsLinkLocalUnicast() && !ip.IsMulticast()
}

// pickIP prefers a private IPv4 address (10/8, 172.16/12, 192.168/16, which
// covers Docker bridges and most LANs), then any other usable IPv4, then IPv6.
func pickIP(addrs []net.Addr) net.IP {
	var public4, any6 net.IP
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok || !usable(ipn.IP) {
			continue
		}
		ip := ipn.IP
		switch {
		case ip.To4() != nil && ip.IsPrivate():
			return ip
		case ip.To4() != nil:
			if public4 == nil {
				public4 = ip
			}
		case any6 == nil:
			any6 = ip
		}
	}
	if public4 != nil {
		return public4
	}
	return any6
}

// NormalizeAddr trims spaces and a scheme so CLUSTER_ADVERTISE_ADDR may be
// written as "10.0.0.5:7831" or "http://10.0.0.5:7831".
func NormalizeAddr(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "http://"), "https://")
	return strings.TrimRight(s, "/")
}
