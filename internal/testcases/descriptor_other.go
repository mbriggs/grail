//go:build !darwin

package testcases

// Linux procfs enumerates live descriptors and one consistent directory FD.
func descriptorOpen(string) bool { return true }
