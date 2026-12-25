package config

import (
	"fmt"
	"math"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const maxDurationSeconds = math.MaxInt64 / int64(time.Second)

func (cfg Config) validate() error {
	httpAddr, err := canonicalAddress(cfg.HTTPListenAddr, true)
	if err != nil {
		return fmt.Errorf("http_listen_addr: %w", err)
	}
	tcpAddr, err := canonicalAddress(cfg.TCPListenAddr, true)
	if err != nil {
		return fmt.Errorf("tcp_listen_addr: %w", err)
	}
	if httpAddr == tcpAddr {
		return fmt.Errorf("http_listen_addr and tcp_listen_addr duplicate the same listener address %q", httpAddr)
	}
	if _, err := canonicalAddress(cfg.SSHUpstream, false); err != nil {
		return fmt.Errorf("ssh_upstream: %w", err)
	}

	if cfg.LoadBalancingPolicy != "round_robin" {
		return fmt.Errorf("load_balancing_policy %q is unsupported; use round_robin", cfg.LoadBalancingPolicy)
	}
	if cfg.RateLimit.MaxRequests <= 0 {
		return fmt.Errorf("rate_limit.max_requests must be greater than zero")
	}
	if err := validateSeconds("rate_limit.window_seconds", cfg.RateLimit.WindowSeconds); err != nil {
		return err
	}
	if err := validateSeconds("timeouts.header_read_seconds", cfg.Timeouts.HeaderReadSeconds); err != nil {
		return err
	}
	if err := validateSeconds("timeouts.upstream_connect_seconds", cfg.Timeouts.UpstreamConnectSeconds); err != nil {
		return err
	}

	if err := validateSeconds("timeouts.body_read_seconds", cfg.Timeouts.BodyReadSeconds); err != nil {
		return err
	}
	if err := validateSeconds("timeouts.upstream_io_seconds", cfg.Timeouts.UpstreamIOSeconds); err != nil {
		return err
	}
	if err := validateSeconds("timeouts.downstream_write_seconds", cfg.Timeouts.DownstreamWriteSeconds); err != nil {
		return err
	}

	if strings.TrimSpace(cfg.Logging.FilePath) == "" {
		return fmt.Errorf("logging.file_path must not be empty")
	}

	if err := validateUpstreamGroups(cfg.UpstreamGroups); err != nil {
		return err
	}
	return validateRoutes(cfg.Routes, cfg.UpstreamGroups)
}

func validateSeconds(field string, seconds int64) error {
	if seconds < 1 || seconds > maxDurationSeconds {
		return fmt.Errorf("%s must be between 1 and %d seconds", field, maxDurationSeconds)
	}
	return nil
}

func validateUpstreamGroups(groups map[string][]string) error {
	if len(groups) == 0 {
		return fmt.Errorf("upstream_groups must contain at least one group")
	}
	for name, destinations := range groups {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("upstream_groups contains an empty group name")
		}
		if len(destinations) == 0 {
			return fmt.Errorf("upstream_groups[%q] must contain at least one destination", name)
		}
		for i, destination := range destinations {
			if _, err := canonicalAddress(destination, false); err != nil {
				return fmt.Errorf("upstream_groups[%q][%d]: %w", name, i, err)
			}
		}
	}
	return nil
}

func validateRoutes(routes []Route, groups map[string][]string) error {
	type routeKey struct{ host, prefix string }

	if len(routes) == 0 {
		return fmt.Errorf("routes must contain at least one rule")
	}

	previous := make(map[routeKey][]int)
	for i, route := range routes {
		host, err := canonicalHost(route.Host)
		if err != nil {
			return fmt.Errorf("routes[%d].host: %w", i, err)
		}
		prefix := route.PathPrefix
		if !strings.HasPrefix(prefix, "/") || strings.ContainsAny(prefix, "?#") ||
			strings.IndexFunc(prefix, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
			return fmt.Errorf("routes[%d].path_prefix must be an absolute path without a query, fragment, or whitespace", i)
		}
		if _, ok := groups[route.Upstream]; !ok {
			return fmt.Errorf("routes[%d].upstream references unknown upstream group %q", i, route.Upstream)
		}
		for j, method := range route.Methods {
			if method == "" || strings.IndexFunc(method, func(r rune) bool {
				return !isASCIILetterOrDigit(r) && !strings.ContainsRune("!#$%&'*+-.^`_|~", r)
			}) >= 0 {
				return fmt.Errorf("routes[%d].methods[%d] is an invalid HTTP method %q", i, j, method)
			}
		}

		key := routeKey{host: host, prefix: prefix}
		for _, j := range previous[key] {
			if methodsOverlap(route.Methods, routes[j].Methods) {
				return fmt.Errorf("routes[%d] and routes[%d] are ambiguous for host %q and path prefix %q", j, i, host, prefix)
			}
		}
		previous[key] = append(previous[key], i)
	}
	return nil
}

func methodsOverlap(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return true
	}
	for _, method := range a {
		if slices.Contains(b, method) {
			return true
		}
	}
	return false
}

// canonicalAddress checks the address without resolving it. Docker service
// names are resolved inside the container when a connection is needed.
func canonicalAddress(address string, listener bool) (string, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return "", fmt.Errorf("invalid address %q: %w", address, err)
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 {
		return "", fmt.Errorf("invalid port in address %q; expected 1 through 65535", address)
	}

	if strings.HasPrefix(address, "[") {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is6() {
			return "", fmt.Errorf("invalid bracketed IPv6 address %q", address)
		}
	}
	if host != "" || !listener {
		host, err = canonicalHost(host)
		if err != nil {
			return "", err
		}
	}
	if listener {
		if ip, err := netip.ParseAddr(host); err == nil && ip.IsUnspecified() {
			host = ""
		}
	}
	return net.JoinHostPort(host, strconv.FormatUint(number, 10)), nil
}

func canonicalHost(host string) (string, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Unmap().String(), nil
	}

	name := strings.TrimSuffix(host, ".")
	if len(name) > 0 && len(name) <= 253 {
		labels := strings.Split(name, ".")
		valid := true
		for _, label := range labels {
			if len(label) == 0 || len(label) > 63 ||
				label[0] == '-' || label[len(label)-1] == '-' ||
				strings.IndexFunc(label, func(r rune) bool { return !isASCIILetterOrDigit(r) && r != '-' }) >= 0 {
				valid = false
				break
			}
		}
		lastLabel := labels[len(labels)-1]
		if valid && (len(labels) == 1 || strings.Trim(lastLabel, "0123456789") != "") {
			return strings.ToLower(name), nil
		}
	}
	return "", fmt.Errorf("invalid host %q; expected a hostname or IP address", host)
}

func isASCIILetterOrDigit(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
}
