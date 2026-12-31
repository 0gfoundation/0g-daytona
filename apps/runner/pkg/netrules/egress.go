// Copyright 2026 0G Labs
// SPDX-License-Identifier: AGPL-3.0

package netrules

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-iptables/iptables"
)

// 0G: sandboxes are kept to the internet. What a sandbox opens to one of the blocked networks is dropped, and so is
// whatever it opens to the runner itself, DNS apart. Answers to the runner and to what a sandbox opened elsewhere pass.
// The rules are the runner's own, so they are there before the first sandbox and after every restart.
const (
	egressChain = "SANDBOX-EGRESS"
	inwardChain = "SANDBOX-TO-RUNNER"

	egressCheckInterval = 10 * time.Second
)

type ruleTable interface {
	ChainExists(table, chain string) (bool, error)
	List(table, chain string) ([]string, error)
	Restore(commands string) error
}

type kernelTable struct{ *iptables.IPTables }

// Restore changes the table in one step: all of it or nothing, and no packet meets a half of it.
func (kernelTable) Restore(commands string) error {
	cmd := exec.Command("iptables-restore", "--noflush", "--wait")
	cmd.Stdin = strings.NewReader(commands)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("iptables-restore: %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

// ownChain is a chain with our rules and nothing else in it.
type ownChain struct {
	name   string
	rules  [][]string
	listed []string // what the table shows when the chain is whole
}

type egressRules struct {
	egress, inward ownChain
}

// newEgressRules takes the networks as CIDRs, comma-separated, and the interface the control plane is behind.
func newEgressRules(blocked string, outside string) (*egressRules, error) {
	networks, err := parseCidrNetworks(blocked)
	if err != nil {
		return nil, err
	}
	if len(networks) == 0 {
		return nil, errors.New("no network to block")
	}
	if outside == "" {
		return nil, errors.New("no interface for the control plane")
	}

	answers := []string{"-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED", "-j", "RETURN"}
	egress := [][]string{answers}
	for _, network := range networks {
		if network.IP.To4() == nil {
			return nil, fmt.Errorf("%s is not an IPv4 network: sandboxes have no IPv6", network)
		}
		egress = append(egress, []string{"-d", network.String(), "-j", "DROP"})
	}

	return &egressRules{
		egress: ownChain{name: egressChain, rules: egress},
		inward: ownChain{name: inwardChain, rules: [][]string{
			{"-i", "lo", "-j", "RETURN"},
			{"-i", outside, "-j", "RETURN"},
			answers,
			{"-p", "udp", "--dport", "53", "-j", "RETURN"},
			{"-p", "tcp", "--dport", "53", "-j", "RETURN"},
			{"-j", "DROP"},
		}},
	}, nil
}

// jumps are where the rules are asked: before any other rule there, or that one could let something pass.
var jumps = []struct{ from, to string }{
	{"DOCKER-USER", egressChain},
	{"FORWARD", "DOCKER-USER"},
	{"INPUT", inwardChain},
}

// ensure puts back what is missing or was changed, and tells whether anything was. Docker makes DOCKER-USER when it
// starts and keeps one that is there already.
func (r *egressRules) ensure(t ruleTable) (bool, error) {
	var chains, rules strings.Builder
	dockers, err := t.ChainExists("filter", "DOCKER-USER")
	if err != nil {
		return false, err
	}
	if !dockers {
		chains.WriteString(":DOCKER-USER - [0:0]\n")
	}
	var renewed []*ownChain
	for _, chain := range []*ownChain{&r.egress, &r.inward} {
		whole, err := chain.whole(t)
		if err != nil {
			return false, err
		}
		if whole {
			continue
		}
		renewed = append(renewed, chain)
		fmt.Fprintf(&chains, ":%s - [0:0]\n", chain.name)
		for _, rule := range chain.rules {
			fmt.Fprintf(&rules, "-A %s %s\n", chain.name, strings.Join(rule, " "))
		}
	}
	for _, jump := range jumps {
		var there []string
		if jump.from != "DOCKER-USER" || dockers {
			if there, err = rulesOf(t, jump.from); err != nil {
				return false, err
			}
		}
		rule := "-j " + jump.to
		first := slices.IndexFunc(there, func(other string) bool { return !strings.Contains(other, "-j "+ChainPrefix) })
		if first >= 0 && there[first] == rule {
			continue
		}
		for _, other := range there {
			if other == rule {
				fmt.Fprintf(&rules, "-D %s %s\n", jump.from, rule)
			}
		}
		fmt.Fprintf(&rules, "-I %s 1 %s\n", jump.from, rule)
	}
	if chains.Len()+rules.Len() == 0 {
		return false, nil
	}
	if err := t.Restore("*filter\n" + chains.String() + rules.String() + "COMMIT\n"); err != nil {
		return false, err
	}
	for _, chain := range renewed {
		if chain.listed, err = t.List("filter", chain.name); err != nil {
			return true, err
		}
	}
	return true, nil
}

func (c *ownChain) whole(t ruleTable) (bool, error) {
	exists, err := t.ChainExists("filter", c.name)
	if err != nil || !exists || c.listed == nil {
		return false, err
	}
	listed, err := t.List("filter", c.name)
	return slices.Equal(listed, c.listed), err
}

func rulesOf(t ruleTable, chain string) ([]string, error) {
	listed, err := t.List("filter", chain)
	var rules []string
	for _, line := range listed {
		if rule, ok := strings.CutPrefix(line, "-A "+chain+" "); ok {
			rules = append(rules, rule)
		}
	}
	return rules, err
}

// BlockEgress puts the rules in place and looks after them until the manager stops.
func (manager *NetRulesManager) BlockEgress(blocked string, outside string) error {
	rules, err := newEgressRules(blocked, outside)
	if err != nil {
		return err
	}
	if err := manager.keepEgress(rules, kernelTable{manager.ipt}, egressCheckInterval); err != nil {
		return err
	}
	manager.log.Info("Sandboxes are kept from private networks", "networks", blocked, "outside", outside)
	return nil
}

func (manager *NetRulesManager) keepEgress(rules *egressRules, table ruleTable, every time.Duration) error {
	ensure := func() (bool, error) {
		manager.mu.Lock()
		defer manager.mu.Unlock()
		return rules.ensure(table)
	}
	if _, err := ensure(); err != nil {
		return err
	}

	go func() {
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			select {
			case <-manager.ctx.Done():
				return
			case <-ticker.C:
				changed, err := ensure()
				if err != nil {
					manager.log.Error("The rules that keep sandboxes from private networks could not be checked", "error", err)
				} else if changed {
					manager.log.Warn("The rules that keep sandboxes from private networks were changed by others and are put back")
				}
			}
		}
	}()
	return nil
}
