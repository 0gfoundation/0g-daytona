// Copyright 2026 0G Labs
// SPDX-License-Identifier: AGPL-3.0

package netrules

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const blockedNetworks = "169.254.0.0/16,100.64.0.0/10,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16"

// fakeTable is the filter table of one kernel, without the kernel.
type fakeTable struct {
	chains map[string][]string
	writes int
	fails  string
}

func newFakeTable() *fakeTable {
	return &fakeTable{chains: map[string][]string{"FORWARD": nil, "INPUT": nil}}
}

func (f *fakeTable) failing(op string, chains ...string) error {
	if f.fails == op {
		return errors.New(op + " failed")
	}
	for _, chain := range chains {
		if _, ok := f.chains[chain]; !ok {
			return fmt.Errorf("%s: no chain by the name %q", op, chain)
		}
	}
	return nil
}

// targetOf is the chain a rule jumps to, if it is one: the kernel takes no jump to a chain that is not there.
func targetOf(rule []string) []string {
	target := rule[slices.Index(rule, "-j")+1]
	if target == "RETURN" || target == "DROP" || target == "ACCEPT" {
		return nil
	}
	return []string{target}
}

func (f *fakeTable) ChainExists(_, chain string) (bool, error) {
	if err := f.failing("exists"); err != nil {
		return false, err
	}
	_, ok := f.chains[chain]
	return ok, nil
}

func (f *fakeTable) List(_, chain string) ([]string, error) {
	if err := f.failing("list", chain); err != nil {
		return nil, err
	}
	out := []string{"-N " + chain}
	if chain == "FORWARD" || chain == "INPUT" {
		out = []string{"-P " + chain + " ACCEPT"}
	}
	for _, rule := range f.chains[chain] {
		out = append(out, "-A "+chain+" "+rule)
	}
	return out, nil
}

// Restore takes all commands or none, like iptables-restore.
func (f *fakeTable) Restore(commands string) error {
	if err := f.failing("restore"); err != nil {
		return err
	}
	next := newFakeTable()
	for chain, rules := range f.chains {
		next.chains[chain] = slices.Clone(rules)
	}
	lines := strings.Split(commands, "\n")
	if n := len(lines); lines[0] != "*filter" || lines[n-2] != "COMMIT" || lines[n-1] != "" {
		return fmt.Errorf("not the whole filter table: %q", commands)
	}
	for _, line := range lines[1 : len(lines)-2] {
		if chain, ok := strings.CutPrefix(line, ":"); ok {
			next.chains[strings.TrimSuffix(chain, " - [0:0]")] = nil
			continue
		}
		op, rest, _ := strings.Cut(line, " ")
		chain, rule, _ := strings.Cut(rest, " ")
		pos := len(next.chains[chain])
		if op == "-I" {
			rule = strings.TrimPrefix(rule, "1 ")
			pos = 0
		}
		if err := next.failing(line, append(targetOf(strings.Fields(rule)), chain)...); err != nil {
			return err
		}
		if op == "-D" {
			if pos = slices.Index(next.chains[chain], rule); pos < 0 {
				return fmt.Errorf("%s: no such rule", line)
			}
			next.chains[chain] = slices.Delete(next.chains[chain], pos, pos+1)
			continue
		}
		next.chains[chain] = slices.Insert(next.chains[chain], pos, rule)
	}
	f.chains = next.chains
	f.writes++
	return nil
}

type packet struct {
	in          string
	to          string
	proto, port string
	answer      bool
}

// verdict walks a chain as the kernel does: the first target decides, RETURN goes back to the caller, the end passes.
func (f *fakeTable) verdict(t *testing.T, chain string, p packet) string {
	t.Helper()
	for _, rule := range f.chains[chain] {
		args := strings.Fields(rule)
		matches, target := true, ""
		for i := 0; i+1 < len(args); i += 2 {
			value := args[i+1]
			switch args[i] {
			case "-i":
				matches = matches && value == p.in
			case "-d":
				_, network, err := net.ParseCIDR(value)
				if err != nil {
					t.Fatal(err)
				}
				matches = matches && network.Contains(net.ParseIP(p.to))
			case "-p":
				matches = matches && value == p.proto
			case "--dport":
				matches = matches && value == p.port
			case "--ctstate":
				matches = matches && value == "RELATED,ESTABLISHED" && p.answer
			case "-s":
				matches = false // another sandbox
			case "-m":
			case "-j":
				target = value
			default:
				t.Fatalf("the test does not know %q in %q", args[i], rule)
			}
		}
		if !matches {
			continue
		}
		switch target {
		case "RETURN":
			return ""
		case "DROP", "ACCEPT":
			return target
		default:
			if v := f.verdict(t, target, p); v != "" {
				return v
			}
		}
	}
	return ""
}

func mustRules(t *testing.T) *egressRules {
	t.Helper()
	rules, err := newEgressRules(blockedNetworks, "eth0")
	if err != nil {
		t.Fatal(err)
	}
	return rules
}

func TestWhatASandboxReaches(t *testing.T) {
	before := newFakeTable()
	after := newFakeTable()
	after.chains["DOCKER-USER"] = []string{"-j DAYTONA-SB-abc -s 172.20.0.9 -p all", "-j RETURN"}
	after.chains["DAYTONA-SB-abc"] = []string{"-j DROP -p all"}
	after.chains["FORWARD"] = []string{"-j DOCKER-USER", "-j ACCEPT"}
	for name, table := range map[string]*fakeTable{"before Docker has started": before, "after": after} {
		t.Run(name, func(t *testing.T) {
			if changed, err := mustRules(t).ensure(table); err != nil || !changed {
				t.Fatal(changed, err)
			}
			for what, p := range map[string]packet{
				"the metadata of the machine": {in: "docker0", to: "169.254.169.254", proto: "tcp", port: "80"},
				"the control plane":           {in: "docker0", to: "172.25.0.4", proto: "tcp", port: "6000"},
				"the machine":                 {in: "docker0", to: "10.128.0.7", proto: "tcp", port: "22"},
				"a neighbour on another net":  {in: "br-12ab", to: "172.21.0.3", proto: "tcp", port: "80"},
				"a private DNS server":        {in: "docker0", to: "192.168.1.1", proto: "udp", port: "53"},
			} {
				if v := table.verdict(t, "FORWARD", p); v != "DROP" {
					t.Errorf("%s: %q, want DROP", what, v)
				}
			}
			for what, p := range map[string]packet{
				"the internet":                 {in: "docker0", to: "1.1.1.1", proto: "tcp", port: "443"},
				"an answer from the internet":  {in: "eth0", to: "172.20.0.9", proto: "tcp", port: "40000", answer: true},
				"an answer to somebody inside": {in: "docker0", to: "172.25.0.4", proto: "tcp", port: "40000", answer: true},
			} {
				if v := table.verdict(t, "FORWARD", p); v == "DROP" {
					t.Errorf("%s is dropped", what)
				}
			}
			for what, p := range map[string]packet{
				"the runner's API":     {in: "docker0", proto: "tcp", port: "3003"},
				"its SSH gateway":      {in: "docker0", proto: "tcp", port: "2220"},
				"its Docker":           {in: "br-12ab", proto: "tcp", port: "2376"},
				"any other port of it": {in: "docker0", proto: "udp", port: "9"},
			} {
				if v := table.verdict(t, "INPUT", p); v != "DROP" {
					t.Errorf("%s: %q, want DROP", what, v)
				}
			}
			for what, p := range map[string]packet{
				"the control plane at the runner":  {in: "eth0", proto: "tcp", port: "3003"},
				"the runner's own health check":    {in: "lo", proto: "tcp", port: "3003"},
				"a sandbox's answer to the runner": {in: "docker0", proto: "tcp", port: "41000", answer: true},
				"a sandbox's DNS question":         {in: "docker0", proto: "udp", port: "53"},
				"a long one":                       {in: "docker0", proto: "tcp", port: "53"},
			} {
				if v := table.verdict(t, "INPUT", p); v == "DROP" {
					t.Errorf("%s is dropped", what)
				}
			}
		})
	}
	if v := after.verdict(t, "FORWARD", packet{in: "docker0", to: "1.1.1.1", proto: "tcp", port: "443"}); v != "ACCEPT" {
		t.Errorf("Docker's own rules do not count any more: %q", v)
	}
}

func TestWhatIsMissingIsPutBack(t *testing.T) {
	rules := mustRules(t)
	whole := newFakeTable()
	if _, err := rules.ensure(whole); err != nil {
		t.Fatal(err)
	}
	whole.chains["DOCKER-USER"] = slices.Insert(whole.chains["DOCKER-USER"], 0, "-s 172.20.0.9/32 -j DAYTONA-SB-abc")
	if changed, err := rules.ensure(whole); err != nil || changed || whole.writes != 1 {
		t.Errorf("%d changes though nothing was missing, %v", whole.writes-1, err)
	}
	whole.chains["DOCKER-USER"] = whole.chains["DOCKER-USER"][1:]

	for name, harm := range map[string]func(*fakeTable){
		"a rule is gone":           func(f *fakeTable) { f.chains[egressChain] = slices.Delete(f.chains[egressChain], 1, 2) },
		"a chain is empty":         func(f *fakeTable) { f.chains[inwardChain] = nil },
		"a chain is gone":          func(f *fakeTable) { delete(f.chains, egressChain); f.chains["DOCKER-USER"] = nil },
		"a rule was put into it":   func(f *fakeTable) { f.chains[egressChain] = slices.Insert(f.chains[egressChain], 0, "-j ACCEPT") },
		"a rule became another":    func(f *fakeTable) { f.chains[inwardChain][5] = "-j ACCEPT" },
		"the order is another":     func(f *fakeTable) { slices.Reverse(f.chains[egressChain]) },
		"Docker's chain was empty": func(f *fakeTable) { f.chains["DOCKER-USER"] = nil },
		"Docker's chain is gone":   func(f *fakeTable) { delete(f.chains, "DOCKER-USER"); f.chains["FORWARD"] = nil },
		"nothing asks it":          func(f *fakeTable) { f.chains["INPUT"] = nil },
	} {
		t.Run(name, func(t *testing.T) {
			table := newFakeTable()
			if _, err := rules.ensure(table); err != nil {
				t.Fatal(err)
			}
			harm(table)
			if changed, err := rules.ensure(table); err != nil || !changed || table.writes != 2 {
				t.Fatalf("put back in %d steps, %v", table.writes-1, err)
			}
			for chain, want := range whole.chains {
				if !slices.Equal(table.chains[chain], want) {
					t.Errorf("%s holds %q, want %q", chain, table.chains[chain], want)
				}
			}
		})
	}
}

func TestNothingIsAskedBeforeTheRules(t *testing.T) {
	registry := packet{in: "br-12ab", to: "172.25.0.4", proto: "tcp", port: "6000"}
	api := packet{in: "br-12ab", proto: "tcp", port: "3003"}
	for name, c := range map[string]struct {
		chain, from string
		before      []string
		p           packet
	}{
		"Docker's own rules before Docker's chain for others": {"FORWARD", "FORWARD", []string{"-i br-12ab -j ACCEPT", "-j DOCKER-USER"}, registry},
		"another's rule in that chain":                        {"DOCKER-USER", "FORWARD", []string{"-s 172.20.0.9/32 -j DAYTONA-SB-abc", "-i br-12ab -j ACCEPT", "-j SANDBOX-EGRESS"}, registry},
		"one that ends the chain":                             {"DOCKER-USER", "FORWARD", []string{"-i br-12ab -j RETURN", "-j SANDBOX-EGRESS", "-j SANDBOX-EGRESS"}, registry},
		"another's rule for the runner":                       {"INPUT", "INPUT", []string{"-p tcp -j ACCEPT", "-j SANDBOX-TO-RUNNER"}, api},
	} {
		t.Run(name, func(t *testing.T) {
			rules, table := mustRules(t), newFakeTable()
			table.chains["DAYTONA-SB-abc"] = []string{"-j DROP -p all"}
			if _, err := rules.ensure(table); err != nil {
				t.Fatal(err)
			}
			table.chains[c.chain] = slices.Clone(c.before)
			if c.from == "FORWARD" {
				table.chains["FORWARD"] = append(table.chains["FORWARD"], "-j ACCEPT")
			}
			if v := table.verdict(t, c.from, c.p); v == "DROP" {
				t.Fatal("the test breaks nothing")
			}
			if changed, err := rules.ensure(table); err != nil || !changed {
				t.Fatal(changed, err)
			}
			if v := table.verdict(t, c.from, c.p); v != "DROP" {
				t.Errorf("%q, want DROP: %q", v, table.chains[c.chain])
			}
			ours := c.before[len(c.before)-1]
			others := slices.DeleteFunc(slices.Clone(c.before), func(rule string) bool { return rule == ours })
			if got := table.chains[c.chain]; got[0] != ours || !slices.Equal(got[1:1+len(others)], others) || slices.Contains(got[1:], ours) {
				t.Errorf("%s holds %q", c.chain, got)
			}
			if changed, err := rules.ensure(table); err != nil || changed {
				t.Errorf("changed once more: %v, %v", changed, err)
			}
		})
	}
}

func TestARunnerThatStartsAnewReplacesTheRulesInOneStep(t *testing.T) {
	table := newFakeTable()
	if _, err := mustRules(t).ensure(table); err != nil {
		t.Fatal(err)
	}
	before := fmt.Sprint(table.chains)
	if _, err := mustRules(t).ensure(table); err != nil || table.writes != 2 {
		t.Fatalf("%d steps, %v", table.writes-1, err)
	}
	if after := fmt.Sprint(table.chains); after != before {
		t.Errorf("%s\nwas\n%s", after, before)
	}
}

func TestARuleThatCannotBeSetIsAnError(t *testing.T) {
	for _, op := range []string{"exists", "list", "restore"} {
		table := newFakeTable()
		table.fails = op
		if _, err := mustRules(t).ensure(table); err == nil {
			t.Errorf("%s failed and nobody was told", op)
		}

		table = newFakeTable()
		if _, err := mustRules(t).ensure(table); err != nil {
			t.Fatal(err)
		}
		table.chains["DOCKER-USER"] = append(table.chains["DOCKER-USER"], "-j RETURN")
		before := fmt.Sprint(table.chains)
		table.fails = op
		if _, err := mustRules(t).ensure(table); err == nil {
			t.Errorf("%s failed and nobody was told", op)
		}
		if after := fmt.Sprint(table.chains); after != before {
			t.Errorf("%s failed, and the table is\n%s\nwas\n%s", op, after, before)
		}
	}
}

type log struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (l *log) Write(line []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(line)
}

func (l *log) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

func TestTheRulesAreLookedAfterUntilTheManagerStops(t *testing.T) {
	said := &log{}
	ctx, cancel := context.WithCancel(context.Background())
	manager := &NetRulesManager{log: slog.New(slog.NewTextHandler(said, nil)), ctx: ctx, cancel: cancel}
	table := newFakeTable()
	table.fails = "restore"
	if err := manager.keepEgress(mustRules(t), table, time.Millisecond); err == nil {
		t.Fatal("the rules could not be set, and the runner goes on")
	}
	table.fails = ""
	if err := manager.keepEgress(mustRules(t), table, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	forward := func() []string {
		manager.mu.Lock()
		defer manager.mu.Unlock()
		return table.chains["FORWARD"]
	}
	empty := func() {
		manager.mu.Lock()
		defer manager.mu.Unlock()
		table.chains["FORWARD"] = nil
	}
	empty()
	for begun := time.Now(); len(forward()) == 0; time.Sleep(time.Millisecond) {
		if time.Since(begun) > 5*time.Second {
			t.Fatal("nobody put the rules back")
		}
	}
	manager.Stop()
	time.Sleep(50 * time.Millisecond)
	if !strings.Contains(said.String(), "put back") {
		t.Errorf("nobody was told: %q", said.String())
	}
	empty()
	time.Sleep(50 * time.Millisecond)
	if len(forward()) != 0 {
		t.Error("a manager that was stopped still changes the rules")
	}
}

func TestSettingsThatBlockNothingAreRefused(t *testing.T) {
	for _, c := range []struct{ blocked, outside string }{
		{"", "eth0"}, {" , ", "eth0"}, {"10.0.0.0/8,somewhere", "eth0"}, {"10.0.0.0", "eth0"}, {"10.0.0.0/8,fc00::/7", "eth0"}, {"10.0.0.0/8", ""},
	} {
		if _, err := newEgressRules(c.blocked, c.outside); err == nil {
			t.Errorf("%q behind %q was taken", c.blocked, c.outside)
		}
	}
}
