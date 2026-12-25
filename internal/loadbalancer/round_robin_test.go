package loadbalancer

import (
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestRoundRobinOrderAndWraparound(t *testing.T) {
	for _, tt := range []struct {
		name         string
		destinations []string
		want         []string
	}{
		{"single", []string{"a:3000"}, []string{"a:3000", "a:3000"}},
		{"two", []string{"a:3000", "b:3000"}, []string{"a:3000", "b:3000", "a:3000", "b:3000"}},
		{"three", []string{"a:3000", "b:3000", "c:3000"}, []string{"a:3000", "b:3000", "c:3000", "a:3000"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := newTestBalancer(t, map[string][]string{"lab": tt.destinations})
			var got []string
			for range tt.want {
				got = append(got, nextTestDestination(t, b, "lab"))
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("selection order = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRoundRobinGroupIsolation(t *testing.T) {
	groups := map[string][]string{
		"one": {"a:3000", "b:3000"},
		"two": {"a:3000", "b:3000"},
	}
	b := newTestBalancer(t, groups)
	groups["one"][0] = "changed:3000"

	// Two routes can refer to "one" by the same configured group name.
	for _, step := range []struct{ group, want string }{
		{"one", "a:3000"}, {"two", "a:3000"}, {"one", "b:3000"},
		{"one", "a:3000"}, {"two", "b:3000"},
	} {
		if got := nextTestDestination(t, b, step.group); got != step.want {
			t.Errorf("group %s returned %s, want %s", step.group, got, step.want)
		}
	}
}

func TestRoundRobinInvalidGroups(t *testing.T) {
	for _, tt := range []struct {
		name, policy string
		groups       map[string][]string
		want         string
	}{
		{"unsupported policy", "random", map[string][]string{"lab": {"a:3000"}}, "policy"},
		{"no groups", RoundRobin, nil, "at least one"},
		{"empty group name", RoundRobin, map[string][]string{"": {"a:3000"}}, "name"},
		{"empty group", RoundRobin, map[string][]string{"lab": {}}, "no destinations"},
		{"blank destination", RoundRobin, map[string][]string{"lab": {" "}}, "empty destination"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := New(tt.policy, tt.groups); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("New error = %v, want %q", err, tt.want)
			}
		})
	}

	b := newTestBalancer(t, map[string][]string{"lab": {"a:3000", "b:3000"}})
	if _, err := b.Next("missing"); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Errorf("Next error for unknown group = %v", err)
	}
	if got := nextTestDestination(t, b, "lab"); got != "a:3000" {
		t.Errorf("failed selection advanced the valid group: got %q", got)
	}
}

func TestRoundRobinConcurrentSelections(t *testing.T) {
	b := newTestBalancer(t, map[string][]string{"lab": {"a:3000", "b:3000", "c:3000"}})
	const total = 302
	type selection struct {
		destination string
		err         error
	}
	selected := make(chan selection, total)
	start := make(chan struct{})
	var clients sync.WaitGroup
	clients.Add(total)
	for range total {
		go func() {
			defer clients.Done()
			<-start
			destination, err := b.Next("lab")
			selected <- selection{destination, err}
		}()
	}
	close(start)
	clients.Wait()
	close(selected)

	counts := make(map[string]int)
	for result := range selected {
		if result.err != nil {
			t.Fatal(result.err)
		}
		counts[result.destination]++
	}
	for name, want := range map[string]int{"a:3000": 101, "b:3000": 101, "c:3000": 100} {
		if counts[name] != want {
			t.Errorf("selections for %s = %d, want %d", name, counts[name], want)
		}
	}
	if got := nextTestDestination(t, b, "lab"); got != "c:3000" {
		t.Errorf("next selection = %q, want c:3000", got)
	}
}

func newTestBalancer(t *testing.T, groups map[string][]string) *Balancer {
	t.Helper()
	b, err := New(RoundRobin, groups)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func nextTestDestination(t *testing.T, b *Balancer, group string) string {
	t.Helper()
	destination, err := b.Next(group)
	if err != nil {
		t.Fatal(err)
	}
	return destination
}
