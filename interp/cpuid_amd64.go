package interp

// cpuidRaw executes CPUID with EAX=leaf, ECX=sub.
func cpuidRaw(leaf, sub uint32) (a, b, c, d uint32)

// xgetbvRaw executes XGETBV for extended control register xcr.
func xgetbvRaw(xcr uint32) (lo, hi uint32)
