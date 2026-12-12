package httpx

import (
	"net/netip"
	"strconv"
	"strings"
)

// privateSubnets gives IpUtils::PRIVATE_SUBNETS
// (vendor/symfony/http-foundation/IpUtils.php lines 21-46).
func privateSubnets() []string {
	return []string{
		"127.0.0.0/8",
		"10.0.0.0/8",
		"192.168.0.0/16",
		"192.0.2.0/24",
		"198.51.100.0/24",
		"203.0.113.0/24",
		"172.16.0.0/12",
		"169.254.0.0/16",
		"198.18.0.0/15",
		"0.0.0.0/8",
		"240.0.0.0/4",
		"100.64.0.0/10",
		"::1/128",
		"fc00::/7",
		"fe80::/10",
		"::ffff:0:0/96",
		"::/128",
		"::/96",
		"2002::/16",
		"2001::/32",
		"2001:db8::/32",
		"2001:0002::/48",
		"64:ff9b::/96",
		"64:ff9b:1::/48",
	}
}

// parseIP is filter_var($s, FILTER_VALIDATE_IP): a plain IPv4 or IPv6
// address, with no zone and no brackets.
func parseIP(s string) (netip.Addr, bool) {
	a, err := netip.ParseAddr(s)
	if err != nil || a.Zone() != "" {
		return netip.Addr{}, false
	}
	return a, true
}

// validIPv4 is filter_var($s, FILTER_VALIDATE_IP, FILTER_FLAG_IPV4).
func validIPv4(s string) (netip.Addr, bool) {
	a, ok := parseIP(s)
	return a, ok && a.Is4()
}

// validIPv6 is filter_var($s, FILTER_VALIDATE_IP, FILTER_FLAG_IPV6).
// An IPv4-mapped form such as ::ffff:1.2.3.4 is IPv6 here, as in PHP.
func validIPv6(s string) (netip.Addr, bool) {
	a, ok := parseIP(s)
	return a, ok && !a.Is4()
}

// checkIP is IpUtils::checkIp (IpUtils.php lines 62-77): it reports if
// requestIP is in one of the addresses or CIDR ranges in ips.
func checkIP(requestIP string, ips []string) bool {
	v6 := strings.Count(requestIP, ":") > 1
	for _, ip := range ips {
		if v6 && checkIP6(requestIP, ip) || !v6 && checkIP4(requestIP, ip) {
			return true
		}
	}
	return false
}

// atoiStrict parses a plain decimal number. A netmask that is not a plain
// number gives false (PHP would coerce some odd strings; see the report).
func atoiStrict(s string) (int, bool) {
	if s == "" || strings.TrimLeft(s, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

// checkIP4 is IpUtils::checkIp4 (IpUtils.php lines 79-112).
func checkIP4(requestIP, ip string) bool {
	req, ok := validIPv4(requestIP)
	if !ok {
		return false
	}
	address, netmask := ip, 32
	if a, m, found := strings.Cut(ip, "/"); found {
		address = a
		if m == "0" {
			_, ok := validIPv4(address)
			return ok
		}
		n, ok := atoiStrict(m)
		if !ok || n > 32 {
			return false
		}
		netmask = n
	}
	addr, ok := validIPv4(address) // ip2long() accepts only a dotted quad
	if !ok {
		return false
	}
	p, err := addr.Prefix(netmask)
	return err == nil && p.Contains(req)
}

// checkIP6 is IpUtils::checkIp6 (IpUtils.php lines 114-189).
func checkIP6(requestIP, ip string) bool {
	req, ok := validIPv6(requestIP)
	if !ok {
		return false
	}
	address, netmask := ip, 128
	if a, m, found := strings.Cut(ip, "/"); found {
		address = a
		if _, ok := validIPv6(address); !ok {
			return false
		}
		if m == "0" {
			return true // (bool) unpack('n*', ...) is true for any address
		}
		n, ok := atoiStrict(m)
		if !ok || n < 1 || n > 128 {
			return false
		}
		netmask = n
	}
	addr, ok := validIPv6(address)
	if !ok {
		return false
	}
	a, b := addr.As16(), req.As16()
	for i := 0; i < netmask; i++ {
		bit := byte(0x80) >> (i % 8)
		if a[i/8]&bit != b[i/8]&bit {
			return false
		}
	}
	return true
}
