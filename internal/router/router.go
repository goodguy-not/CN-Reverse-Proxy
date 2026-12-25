// Package router matches parsed requests to configured upstream groups.
package router

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"

	"cn-reverse-proxy/internal/config"
	"cn-reverse-proxy/internal/httpmsg"
)

var ErrNoRoute = errors.New("no matching route")

type Group struct {
	Name         string
	Destinations []string
}

type Match struct {
	Group
	Host       string
	PathPrefix string
}

type rule struct {
	host    string
	prefix  string
	methods []string
	group   Group
}

type Router struct {
	byHost map[string][]rule
}

// New takes a snapshot of the validated configuration.
func New(cfg config.Config) *Router {
	groups := make(map[string]Group, len(cfg.UpstreamGroups))
	for name, destinations := range cfg.UpstreamGroups {
		groups[name] = Group{Name: name, Destinations: slices.Clone(destinations)}
	}

	r := &Router{byHost: make(map[string][]rule)}
	for _, route := range cfg.Routes {
		host := normalizeHost(route.Host)
		r.byHost[host] = append(r.byHost[host], rule{
			host:    route.Host,
			prefix:  route.PathPrefix,
			methods: slices.Clone(route.Methods),
			group:   groups[route.Upstream],
		})
	}
	return r
}

// Match returns the longest eligible rule and its upstream group.
func (r *Router) Match(request *httpmsg.Request) (Match, error) {
	host := normalizeHost(request.Host)
	var best rule
	for _, candidate := range r.byHost[host] {
		if len(candidate.prefix) <= len(best.prefix) ||
			!matchesPrefix(request.Path, candidate.prefix) ||
			len(candidate.methods) != 0 && !slices.Contains(candidate.methods, request.Method) {
			continue
		}
		best = candidate
	}
	if best.prefix == "" {
		return Match{}, fmt.Errorf("%w for %s %s on %q", ErrNoRoute, request.Method, request.Path, host)
	}
	return Match{
		Group:      Group{Name: best.group.Name, Destinations: slices.Clone(best.group.Destinations)},
		Host:       best.host,
		PathPrefix: best.prefix,
	}, nil
}

func matchesPrefix(path, prefix string) bool {
	remainder, ok := strings.CutPrefix(path, prefix)
	return ok && (remainder == "" || strings.HasSuffix(prefix, "/") || remainder[0] == '/')
}

func normalizeHost(host string) string {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Unmap().String()
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}
