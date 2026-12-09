// SSE2/SSSE3/SSE4.1/SHA/AVX2 intrinsics as used by the sha1/sha2 crates, with
// lanes printed through {:x?} (Debug with hex integers). Expected output was
// recorded from rustc on hardware with SHA-NI and AVX2.
use core::arch::x86_64::*;

fn lanes(a: __m128i) -> [u32; 4] {
    let mut out = [0u32; 4];
    unsafe { _mm_storeu_si128(out.as_mut_ptr() as *mut __m128i, a) };
    out
}

fn lanes256(a: __m256i) -> ([u32; 4], [u32; 4]) {
    unsafe { (lanes(_mm256_extracti128_si256(a, 0)), lanes(_mm256_extracti128_si256(a, 1))) }
}

#[target_feature(enable = "sha,sse2,ssse3,sse4.1,avx2")]
unsafe fn run() {
    let mut bytes = [0u8; 32];
    for i in 0..32 {
        bytes[i] = (i as u8).wrapping_mul(37).wrapping_add(11);
    }
    let a = _mm_loadu_si128(bytes.as_ptr() as *const __m128i);
    let b = _mm_loadu_si128((bytes.as_ptr() as *const __m128i).add(1));
    let c = _mm_set_epi32(0x0123_4567, -0x7654_3211, 0x0bad_f00d, 0x7fff_ffff);
    let d = _mm_setr_epi32(1, 2, 3, 4);
    let e = _mm_set_epi64x(0x0001_0203_0405_0607, 0x0809_0A0B_0C0D_0E0F);
    println!("{:x?} {:x?} {:x?} {:x?} {:x?}", lanes(a), lanes(b), lanes(c), lanes(d), lanes(e));
    println!("{:x?}", lanes(_mm_add_epi32(a, c)));
    println!("{:x?}", lanes(_mm_add_epi64(a, c)));
    println!("{:x?}", lanes(_mm_xor_si128(a, b)));
    println!("{:x?}", lanes(_mm_shuffle_epi8(a, e)));
    println!("{:x?}", lanes(_mm_shuffle_epi32(c, 0x1B)));
    println!("{:x?}", lanes(_mm_shuffle_epi32(c, 0xB1)));
    println!("{:x} {:x}", _mm_extract_epi32(c, 0), _mm_extract_epi32(c, 3));
    println!("{:x?}", lanes(_mm_alignr_epi8(a, b, 4)));
    println!("{:x?}", lanes(_mm_alignr_epi8(a, b, 8)));
    println!("{:x?}", lanes(_mm_blend_epi16(a, b, 0xF0)));
    println!("{:x?}", lanes(_mm_srli_epi64(c, 7)));
    println!("{:x?}", lanes(_mm_slli_epi64(c, 9)));
    println!("{:x?}", lanes(_mm_setzero_si128()));
    for f in 0..4 {
        match f {
            0 => println!("{:x?}", lanes(_mm_sha1rnds4_epu32(a, b, 0))),
            1 => println!("{:x?}", lanes(_mm_sha1rnds4_epu32(a, b, 1))),
            2 => println!("{:x?}", lanes(_mm_sha1rnds4_epu32(a, b, 2))),
            _ => println!("{:x?}", lanes(_mm_sha1rnds4_epu32(a, b, 3))),
        }
    }
    println!("{:x?}", lanes(_mm_sha1nexte_epu32(a, b)));
    println!("{:x?}", lanes(_mm_sha1msg1_epu32(a, b)));
    println!("{:x?}", lanes(_mm_sha1msg2_epu32(a, b)));
    println!("{:x?}", lanes(_mm_sha256rnds2_epu32(a, b, c)));
    println!("{:x?}", lanes(_mm_sha256msg1_epu32(a, b)));
    println!("{:x?}", lanes(_mm_sha256msg2_epu32(a, b)));
    let w = _mm256_set_m128i(a, b);
    let z = _mm256_set_epi64x(1, -2, 3, -4);
    println!("{:x?}", lanes256(w));
    println!("{:x?}", lanes256(z));
    println!("{:x?}", lanes256(_mm256_add_epi64(w, z)));
    println!("{:x?}", lanes256(_mm256_xor_si256(w, z)));
    println!("{:x?}", lanes256(_mm256_shuffle_epi8(w, _mm256_set_m128i(e, e))));
    println!("{:x?}", lanes256(_mm256_alignr_epi8(w, z, 8)));
    println!("{:x?}", lanes256(_mm256_srli_epi64(w, 3)));
    println!("{:x?}", lanes256(_mm256_slli_epi64(w, 5)));
    println!("{:x?}", lanes256(_mm256_insertf128_si256(z, a, 1)));
    println!("{:x?}", lanes256(_mm256_insertf128_si256(z, a, 0)));
    println!("{:x?}", lanes256(_mm256_setzero_si256()));
}

fn main() {
    // The intrinsics are portable in gorust; recorded on a host with SHA/AVX2.
    unsafe { run() }
}
