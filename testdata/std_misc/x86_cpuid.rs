// core::arch::x86_64::{__cpuid, __cpuid_count, CpuidResult, _xgetbv} and
// is_x86_feature_detected! (bare and std::-qualified). Output is host
// independent: only features every x86_64 CPU has are printed, and each
// detected feature is compared with a raw CPUID reading.
use core::arch::x86_64::{CpuidResult, __cpuid, __cpuid_count, _xgetbv, _XCR_XFEATURE_ENABLED_MASK};

fn bit(v: u32, b: u32) -> bool {
    v & (1 << b) != 0
}

fn main() {
    let l1: CpuidResult = unsafe { __cpuid(1) };
    let max = unsafe { __cpuid(0) }.eax;
    let l7 = if max >= 7 { unsafe { __cpuid_count(7, 0) } } else { CpuidResult { eax: 0, ebx: 0, ecx: 0, edx: 0 } };
    let osxsave = bit(l1.ecx, 27);
    let xcr0 = if osxsave { unsafe { _xgetbv(_XCR_XFEATURE_ENABLED_MASK) } } else { 0 };
    let avx_os = xcr0 & 0b110 == 0b110;

    println!("sse {} sse2 {} fxsr {}", is_x86_feature_detected!("sse"), std::is_x86_feature_detected!("sse2"), is_x86_feature_detected!("fxsr"));
    println!("raw sse2 {} max_leaf>=1 {}", bit(l1.edx, 26), max >= 1);
    let checks = [
        ("sse3", is_x86_feature_detected!("sse3"), bit(l1.ecx, 0)),
        ("ssse3", is_x86_feature_detected!("ssse3"), bit(l1.ecx, 9)),
        ("sse4.1", is_x86_feature_detected!("sse4.1"), bit(l1.ecx, 19)),
        ("sse4.2", is_x86_feature_detected!("sse4.2"), bit(l1.ecx, 20)),
        ("popcnt", is_x86_feature_detected!("popcnt"), bit(l1.ecx, 23)),
        ("aes", is_x86_feature_detected!("aes"), bit(l1.ecx, 25)),
        ("avx", is_x86_feature_detected!("avx"), bit(l1.ecx, 28) && avx_os),
        ("avx2", is_x86_feature_detected!("avx2"), bit(l7.ebx, 5) && avx_os),
        ("bmi1", is_x86_feature_detected!("bmi1"), bit(l7.ebx, 3)),
        ("bmi2", is_x86_feature_detected!("bmi2"), bit(l7.ebx, 8)),
    ];
    for (name, detected, raw) in checks {
        println!("{} consistent {}", name, detected == raw);
    }
    let r = unsafe { __cpuid(0) };
    let again = unsafe { __cpuid(0) };
    println!("stable {}", r == again);
}
