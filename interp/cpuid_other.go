//go:build !amd64

package interp

// On other hosts core::arch::x86_64 reports no features.
func cpuidRaw(leaf, sub uint32) (a, b, c, d uint32) { return 0, 0, 0, 0 }

func xgetbvRaw(xcr uint32) (lo, hi uint32) { return 0, 0 }
