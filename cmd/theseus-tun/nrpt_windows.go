package main

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	// rulesKey has the rules by which Windows chooses the DNS server for a
	// name, the Name Resolution Policy Table (see Get-DnsClientNrptRule).
	rulesKey = `SYSTEM\CurrentControlSet\Services\Dnscache\Parameters\DnsPolicyConfig`
	// policyKey has those of a group policy. When it exists, Windows ignores
	// the others.
	policyKey = `SOFTWARE\Policies\Microsoft\Windows NT\DNSClient\DnsPolicyConfig`
	// ruleComment marks our rules, so that no others are ever removed.
	ruleComment = "Written by theseus-tun, which removes it again."
	// maxRuleNames is how many domains Windows takes in a rule.
	maxRuleNames = 50
)

// dnsRules are our rules in the registry.
type dnsRules struct {
	root   registry.Key
	path   string
	server string
	names  [][]string // of each rule
	made   bool       // whether the key was made by us
}

// ruleName returns the registry key of our rule i.
func ruleName(i int) string { return fmt.Sprintf("{6f0c1b52-7d0e-4c39-9d55-7e5e05%06x}", i) }

func (r *dnsRules) set(zones []string) (skipped []string, err error) {
	taken, err := othersNames(r.root, r.path)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, z := range zones {
		if n := "." + z; !allowedZone(z) || taken[n] {
			skipped = append(skipped, z)
		} else {
			names = append(names, n)
		}
	}
	k, existed, err := registry.CreateKey(r.root, r.path, registry.CREATE_SUB_KEY)
	if err != nil {
		return nil, fmt.Errorf("write the DNS rules: %w", err)
	}
	defer k.Close()
	r.made = r.made || !existed
	rules := slices.Collect(slices.Chunk(names, maxRuleNames))
	for i, n := range rules {
		if i < len(r.names) && slices.Equal(n, r.names[i]) {
			continue
		}
		if err := r.write(k, ruleName(i), n); err != nil {
			return nil, fmt.Errorf("write the DNS rules: %w", err)
		}
		if i == len(r.names) {
			r.names = append(r.names, n)
		} else {
			r.names[i] = n
		}
	}
	for len(r.names) > len(rules) {
		if err := registry.DeleteKey(k, ruleName(len(r.names)-1)); err != nil {
			return nil, fmt.Errorf("remove a DNS rule: %w", err)
		}
		r.names = r.names[:len(r.names)-1]
	}
	return skipped, nil
}

func (r *dnsRules) write(parent registry.Key, name string, names []string) error {
	k, _, err := registry.CreateKey(parent, name, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return errors.Join(
		k.SetStringValue("Comment", ruleComment), // first, for cleanUp
		k.SetDWordValue("Version", 1),
		k.SetStringsValue("Name", names),
		k.SetStringValue("GenericDNSServers", r.server),
		k.SetDWordValue("ConfigOptions", 8), // that there are GenericDNSServers
	)
}

func (r *dnsRules) remove() {
	cleanUp(r.root, r.path)
	if r.made {
		_ = registry.DeleteKey(r.root, r.path) // fails when something else has put a rule there
	}
	r.names, r.made = nil, false
}

// eachRule calls f with each rule in a key, which need not exist.
func eachRule(root registry.Key, path string, f func(name string, k registry.Key)) error {
	k, err := registry.OpenKey(root, path, registry.ENUMERATE_SUB_KEYS)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the DNS rules: %w", err)
	}
	defer k.Close()
	names, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return fmt.Errorf("read the DNS rules: %w", err)
	}
	for _, n := range names {
		if rule, err := registry.OpenKey(k, n, registry.QUERY_VALUE); err == nil {
			f(n, rule)
			rule.Close()
		}
	}
	return nil
}

func ours(rule registry.Key) bool {
	c, _, err := rule.GetStringValue("Comment")
	return err == nil && c == ruleComment
}

// othersNames returns the domains in rules that are not ours.
func othersNames(root registry.Key, path string) (map[string]bool, error) {
	out := map[string]bool{}
	err := eachRule(root, path, func(_ string, k registry.Key) {
		if ours(k) {
			return
		}
		names, _, _ := k.GetStringsValue("Name")
		for _, n := range names {
			out[strings.ToLower(n)] = true
		}
	})
	return out, err
}

// cleanUp removes our rules, also those that a service that was killed left behind.
func cleanUp(root registry.Key, path string) {
	var names []string
	err := eachRule(root, path, func(n string, k registry.Key) {
		if ours(k) {
			names = append(names, n)
		}
	})
	for _, n := range names {
		err = errors.Join(err, registry.DeleteKey(root, path+`\`+n))
	}
	if err != nil {
		log.Print("clean up: ", err)
	}
}

// checkPolicy refuses to go on when a group policy makes Windows ignore our
// rules. Its key does so even without any rules.
func checkPolicy(root registry.Key, path string) error {
	k, err := registry.OpenKey(root, path, registry.ENUMERATE_SUB_KEYS)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the group policy: %w", err)
	}
	defer k.Close()
	names, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return fmt.Errorf("read the group policy: %w", err)
	}
	if len(names) > 0 {
		return errors.New("a group policy decides which DNS servers this computer asks (its Name Resolution Policy Table), so that Windows would not ask Theseus")
	}
	return fmt.Errorf("a group policy for DNS that has no rules left makes Windows ignore those of Theseus; an administrator can delete the empty registry key HKLM\\%s", path)
}

var flushDNS = windows.NewLazySystemDLL("dnsapi.dll").NewProc("DnsFlushResolverCache")

// reloadDNS has Windows read the rules again and forget earlier answers.
func reloadDNS() {
	if err := notifyDNSClient(); err != nil {
		log.Print("tell the DNS client of the new rules: ", err)
	}
	if flushDNS.Find() == nil {
		_, _, _ = flushDNS.Call()
	}
}

func notifyDNSClient() error {
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return err
	}
	defer windows.CloseServiceHandle(m)
	name, _ := windows.UTF16PtrFromString("Dnscache")
	h, err := windows.OpenService(m, name, windows.SERVICE_PAUSE_CONTINUE) // all that it takes
	if err != nil {
		return err
	}
	s := mgr.Service{Name: "Dnscache", Handle: h}
	defer s.Close()
	_, err = s.Control(svc.ParamChange)
	return err
}
