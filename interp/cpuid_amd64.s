#include "textflag.h"

// func cpuidRaw(leaf, sub uint32) (a, b, c, d uint32)
TEXT ·cpuidRaw(SB), NOSPLIT, $0-24
	MOVL leaf+0(FP), AX
	MOVL sub+4(FP), CX
	CPUID
	MOVL AX, a+8(FP)
	MOVL BX, b+12(FP)
	MOVL CX, c+16(FP)
	MOVL DX, d+20(FP)
	RET

// func xgetbvRaw(xcr uint32) (lo, hi uint32)
TEXT ·xgetbvRaw(SB), NOSPLIT, $0-16
	MOVL xcr+0(FP), CX
	BYTE $0x0f; BYTE $0x01; BYTE $0xd0 // XGETBV
	MOVL AX, lo+8(FP)
	MOVL DX, hi+12(FP)
	RET
