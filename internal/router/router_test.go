package router

import (
	"bufio"
	"errors"
	"slices"
	"strings"
	"testing"

	"cn-reverse-proxy/internal/config"
	"cn-reverse-proxy/internal/httpmsg"
)

func TestMatchConfiguredRoutes(t *testing.T) {
	routes := New(config.Config{
		UpstreamGroups: map[string][]string{
			"frontend1": {"frontend1:3000"},
			"frontend2": {"frontend2:3000"},
			"balanced":  {"frontend1:3000", "frontend2:3000"},
			"backend":   {"backend:3000"},
		},
		Routes: []config.Route{
			{Host: "alpha.test", PathPrefix: "/", Upstream: "frontend1"},
			{Host: "beta.test", PathPrefix: "/", Upstream: "frontend2"},
			{Host: "alpha.test", PathPrefix: "/health", Methods: []string{"GET"}, Upstream: "backend"},
			{Host: "alpha.test", PathPrefix: "/echo", Methods: []string{"POST"}, Upstream: "backend"},
			{Host: "alpha.test", PathPrefix: "/balanced", Upstream: "balanced"},
			{Host: "alpha.test", PathPrefix: "/balanced/audit", Upstream: "backend"},
			{Host: "gamma.test", PathPrefix: "/docs/", Upstream: "backend"},
			{Host: "2001:db8::1", PathPrefix: "/", Upstream: "backend"},
		},
	})

	tests := []struct {
		name, host, method, target, group string
	}{
		{name: "alpha root", host: "alpha.test", method: "GET", target: "/", group: "frontend1"},
		{name: "beta root", host: "beta.test", method: "GET", target: "/", group: "frontend2"},
		{name: "case and port", host: "ALPHA.TEST:8080", method: "GET", target: "/health", group: "backend"},
		{name: "trailing DNS dot", host: "alpha.test.:8080", method: "GET", target: "/", group: "frontend1"},
		{name: "query omitted", host: "alpha.test", method: "GET", target: "/health?extra=/echo", group: "backend"},
		{name: "POST allowed", host: "alpha.test", method: "POST", target: "/echo", group: "backend"},
		{name: "method mismatch falls back", host: "alpha.test", method: "GET", target: "/echo", group: "frontend1"},
		{name: "method case matters", host: "alpha.test", method: "get", target: "/health", group: "frontend1"},
		{name: "all methods", host: "alpha.test", method: "DELETE", target: "/balanced", group: "balanced"},
		{name: "longest prefix", host: "alpha.test", method: "GET", target: "/balanced/audit/1", group: "backend"},
		{name: "path segment boundary", host: "alpha.test", method: "GET", target: "/balanced/audits", group: "balanced"},
		{name: "root fallback", host: "alpha.test", method: "GET", target: "/healthcheck", group: "frontend1"},
		{name: "encoded slash stays escaped", host: "alpha.test", method: "GET", target: "/health%2Fdetail", group: "frontend1"},
		{name: "trailing slash prefix", host: "gamma.test", method: "GET", target: "/docs/usage", group: "backend"},
		{name: "no matching path", host: "gamma.test", method: "GET", target: "/docs"},
		{name: "unknown hostname", host: "unknown.test", method: "GET", target: "/"},
		{name: "IPv6 with port", host: "[2001:0db8::1]:8080", method: "GET", target: "/", group: "backend"},
		{name: "IPv6 without port", host: "[2001:db8::1]", method: "GET", target: "/", group: "backend"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wire := tt.method + " " + tt.target + " HTTP/1.1\r\nHost: " + tt.host + "\r\n\r\n"
			req, err := httpmsg.ReadRequest(bufio.NewReader(strings.NewReader(wire)))
			if err != nil {
				t.Fatal(err)
			}
			group, err := routes.Match(req)
			if req.Target != tt.target {
				t.Errorf("Match changed target to %q, want %q", req.Target, tt.target)
			}
			if tt.group == "" {
				if !errors.Is(err, ErrNoRoute) {
					t.Errorf("Match error = %v, want ErrNoRoute", err)
				}
				return
			}
			if err != nil || group.Name != tt.group {
				t.Fatalf("Match = %+v, %v; want group %q", group, err, tt.group)
			}
			if tt.group == "balanced" && !slices.Equal(group.Destinations, []string{"frontend1:3000", "frontend2:3000"}) {
				t.Errorf("balanced group contains %q, want both destinations", group.Destinations)
			}
		})
	}
}
