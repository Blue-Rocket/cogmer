//go:build !docker

package main

import (
	"os"
	"testing"
)

// The binaries that tests build are shared, so the process removes them when it is done.
func TestMain(m *testing.M) {
	forgetInheritedHome()
	_ = os.Setenv(domainVar, testDomain)
	installTestRoot()
	installPeersRelay()
	code := m.Run()
	removeSharedBuilds()
	os.Exit(code)
}
