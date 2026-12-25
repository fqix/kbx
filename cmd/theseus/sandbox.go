package main

import (
	"fmt"
	"regexp"
	"strings"
)

// sandboxBlocked reports whether AppArmor keeps this process from creating
// user namespaces: the restriction is on and no profile applies to it. A
// profile that allows them shows as "theseus-desktop (unconfined)".
func sandboxBlocked(restrict, label string) bool {
	return strings.TrimSpace(restrict) == "1" && strings.TrimSpace(strings.TrimRight(label, "\x00")) == "unconfined"
}

// plainPathRE matches the paths that mean themselves both to a shell inside
// single quotes and to AppArmor inside double quotes, where * ? [ ] { } and
// others are patterns.
var plainPathRE = regexp.MustCompile(`^[A-Za-z0-9/._ @+-]+$`)

// sandboxHelp tells the user of a copy without a profile what to do. The
// profile is named after the user: each copy on a computer needs its own.
func sandboxHelp(exe string, uid int) string {
	msg := `this system lets only programs with an AppArmor profile use the sandbox of WebKitGTK, which shows Theseus's interface (Ubuntu 24.04 and later do).

Install Theseus from its .deb package, which brings a profile and keeps Theseus where only an administrator can change it.`
	if !plainPathRE.MatchString(exe) {
		return msg + fmt.Sprintf(`

To allow this copy instead, give %s an AppArmor profile with the rule "userns,".
`, exe)
	}
	name := fmt.Sprintf("theseus-uid%d", uid)
	return msg + fmt.Sprintf(`

To allow this copy instead (whatever replaces the file then gets the same permission):

  printf '%%s\n' 'abi <abi/4.0>,' 'include <tunables/global>' 'profile %[1]s "%[2]s" flags=(unconfined) {' '  userns,' '}' | sudo tee /etc/apparmor.d/%[1]s
  sudo apparmor_parser -r /etc/apparmor.d/%[1]s
`, name, exe)
}
