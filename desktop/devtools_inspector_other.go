//go:build !darwin || !devtools || !private_mac_apis

package main

import "unsafe"

// enableMacWebInspector is a no-op outside macOS devtools builds.
func enableMacWebInspector(_ unsafe.Pointer) {}
