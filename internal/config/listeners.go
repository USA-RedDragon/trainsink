package config

import (
	"fmt"
	"net/netip"
	"strings"
)

// Metrics selects a separate Prometheus listener.
type Metrics struct {
	Enabled        bool     `name:"enabled" default:"false" description:"Serve Prometheus metrics on a separate listener"`
	Bind           string   `name:"bind" default:"[::]" description:"Metrics listen address"`
	Port           uint16   `name:"port" default:"9000" description:"Metrics listen port"`
	TrustedProxies []string `name:"trusted-proxies" description:"Proxy IPs or CIDRs trusted for metrics client addresses"`
}

// PProf selects a separate profiling listener.
type PProf struct {
	Enabled        bool     `name:"enabled" default:"false" description:"Serve Go profiles on a separate listener"`
	Bind           string   `name:"bind" default:"[::]" description:"Profiling listen address"`
	Port           uint16   `name:"port" default:"6060" description:"Profiling listen port"`
	TrustedProxies []string `name:"trusted-proxies" description:"Proxy IPs or CIDRs trusted for profiling client addresses"`
}

func validateListener(name, bind string, port uint16, proxies []string) error {
	if strings.TrimSpace(bind) == "" || port == 0 {
		return fmt.Errorf("invalid %s bind address or port", name)
	}
	for _, raw := range proxies {
		if _, err := ProxyPrefix(raw); err != nil {
			return fmt.Errorf("invalid %s trusted proxy: %w", name, err)
		}
	}
	return nil
}

// ProxyPrefix accepts a host address or an entire proxy network.
func ProxyPrefix(raw string) (netip.Prefix, error) {
	if ip, err := netip.ParseAddr(raw); err == nil {
		return netip.PrefixFrom(ip, ip.BitLen()), nil
	}
	return netip.ParsePrefix(raw)
}
