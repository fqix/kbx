package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	// tcpipKey has the computer's DNS suffix search list and its own domain.
	tcpipKey = `SYSTEM\CurrentControlSet\Services\Tcpip\Parameters`
	// searchPolicyKey has the search list of a group policy, which Windows
	// then uses and no other.
	searchPolicyKey = `SOFTWARE\Policies\Microsoft\Windows NT\DNSClient`
	// searchStateKey says what we did to the search list, for removing it
	// again, also after the service was killed. It goes with the service.
	searchStateKey = `SYSTEM\CurrentControlSet\Services\` + serviceName + `\SearchList`
)

// searchList puts the domain that completes bare names first in the computer's
// DNS suffix search list while the network is up.
//
// The interface has that domain as its DNS suffix, which is enough for Windows
// to find a bare name, but only after it has waited for answers by broadcast
// that never come: 2.7 seconds for every name it does not remember (Windows 11
// and Windows Server 2025). With the domain in the search list it asks for the
// completed name first. The rules still decide which names reach Theseus.
//
// A search list replaces the suffixes Windows otherwise uses, so the list is
// only touched where that loses nothing: not when a group policy sets it and
// not on a computer that belongs to a domain, whose own names would no longer
// be completed. Those keep waiting.
type searchList struct {
	root                 registry.Key
	tcpip, policy, state string
}

func systemSearchList() *searchList {
	return &searchList{root: registry.LOCAL_MACHINE, tcpip: tcpipKey, policy: searchPolicyKey, state: searchStateKey}
}

// add puts domain first in the list. Without a list, Windows completes names
// with the DNS suffixes of the interfaces; others are those, to keep it so.
func (l *searchList) add(domain string, others []string) error {
	if err := l.remove(); err != nil { // what one that was killed left
		return err
	}
	if registryString(l.root, l.policy, "SearchList") != "" {
		return errors.New("a group policy sets the DNS suffix search list")
	}
	before := registryString(l.root, l.tcpip, "SearchList")
	written, added := domain+","+before, domain // their list stays as it is, after ours
	if before == "" {
		if registryString(l.root, l.tcpip, "Domain") != "" || registryString(l.root, l.tcpip, "NV Domain") != "" {
			return errors.New("this computer belongs to a domain, whose names a search list would no longer complete")
		}
		list := []string{domain}
		for _, o := range others {
			if !slices.ContainsFunc(list, func(s string) bool { return strings.EqualFold(s, o) }) {
				list = append(list, o)
			}
		}
		written = strings.Join(list, ",")
		added = written
	}
	// first what remove needs: the list may be all that a killed service leaves
	state, _, err := registry.CreateKey(l.root, l.state, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("write the DNS suffix search list: %w", err)
	}
	defer state.Close()
	if err := errors.Join(state.SetStringValue("Added", added), state.SetStringValue("Before", before), state.SetStringValue("Written", written)); err != nil {
		return fmt.Errorf("write the DNS suffix search list: %w", err)
	}
	if err := setRegistryString(l.root, l.tcpip, "SearchList", written); err != nil {
		return fmt.Errorf("write the DNS suffix search list: %w", err)
	}
	return nil
}

// remove takes out of the list what add put there: the list is as before if
// nobody changed it since, and without our entries otherwise.
func (l *searchList) remove() error {
	state, err := registry.OpenKey(l.root, l.state, registry.QUERY_VALUE)
	if err != nil {
		return nil // nothing of ours is there
	}
	added, _, _ := state.GetStringValue("Added")
	before, _, _ := state.GetStringValue("Before")
	written, _, _ := state.GetStringValue("Written")
	state.Close()
	if now := registryString(l.root, l.tcpip, "SearchList"); now != written {
		ours := strings.Split(added, ",")
		before = strings.Join(slices.DeleteFunc(strings.Split(now, ","), func(s string) bool {
			return s == "" || slices.ContainsFunc(ours, func(o string) bool { return strings.EqualFold(o, s) })
		}), ",")
	}
	if added != "" {
		if err := setRegistryString(l.root, l.tcpip, "SearchList", before); err != nil {
			return fmt.Errorf("put the DNS suffix search list back: %w", err) // the note stays, for the next try
		}
	}
	if err := registry.DeleteKey(l.root, l.state); err != nil {
		return fmt.Errorf("put the DNS suffix search list back: %w", err)
	}
	return nil
}

// registryString returns a string in the registry, or "" when it is not there.
func registryString(root registry.Key, path, name string) string {
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, _ := k.GetStringValue(name)
	return strings.TrimSpace(v)
}

// setRegistryString writes a string to a key that is there; an empty one
// takes the value away.
func setRegistryString(root registry.Key, path, name, value string) error {
	k, err := registry.OpenKey(root, path, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if value == "" {
		if err := k.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
		return nil
	}
	return k.SetStringValue(name, value)
}

// interfaceSuffixes returns the DNS suffixes of the interfaces that are up.
func interfaceSuffixes() ([]string, error) {
	size := uint32(16 << 10)
	var buf []byte
	for {
		buf = make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC,
			windows.GAA_FLAG_SKIP_UNICAST|windows.GAA_FLAG_SKIP_ANYCAST|windows.GAA_FLAG_SKIP_MULTICAST|windows.GAA_FLAG_SKIP_DNS_SERVER|windows.GAA_FLAG_SKIP_FRIENDLY_NAME,
			0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == nil {
			break
		}
		if err != windows.ERROR_BUFFER_OVERFLOW {
			return nil, fmt.Errorf("find the interfaces' DNS suffixes: %w", err)
		}
	}
	var out []string
	for a := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); a != nil; a = a.Next {
		if s := windows.UTF16PtrToString(a.DnsSuffix); a.OperStatus == windows.IfOperStatusUp && s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out, nil
}
