// Package loadbalancer selects a destination from a configured upstream group.
package loadbalancer

import (
	"fmt"
	"slices"
	"strings"
	"sync"
)

const RoundRobin = "round_robin"

type Balancer struct {
	groups map[string]*group
}

type group struct {
	mu           sync.Mutex
	destinations []string
	next         int
}

// New snapshots the groups from the validated proxy configuration.
func New(policy string, upstreamGroups map[string][]string) (*Balancer, error) {
	if policy != RoundRobin {
		return nil, fmt.Errorf("unsupported load-balancing policy %q", policy)
	}
	if len(upstreamGroups) == 0 {
		return nil, fmt.Errorf("load balancer requires at least one upstream group")
	}

	b := &Balancer{groups: make(map[string]*group, len(upstreamGroups))}
	for name, destinations := range upstreamGroups {
		if strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("upstream group name is empty")
		}
		if len(destinations) == 0 {
			return nil, fmt.Errorf("upstream group %q has no destinations", name)
		}
		for i, destination := range destinations {
			if strings.TrimSpace(destination) == "" {
				return nil, fmt.Errorf("upstream group %q has an empty destination at index %d", name, i)
			}
		}

		b.groups[name] = &group{destinations: slices.Clone(destinations)}
	}
	return b, nil
}

// Next selects and advances one turn regardless of the eventual dial result.
func (b *Balancer) Next(name string) (string, error) {
	g, ok := b.groups[name]
	if !ok {
		return "", fmt.Errorf("unknown upstream group %q", name)
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	destination := g.destinations[g.next]
	if g.next == len(g.destinations)-1 {
		g.next = 0
	} else {
		g.next++
	}
	return destination, nil
}
