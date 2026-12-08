cpufeatures::new!(cpuid_sse2, "sse2");
cpufeatures::new!(cpuid_bogus_combo, "sse2", "sse4.1");

fn main() {
    let (tok, has) = cpuid_sse2::init_get();
    println!("sse2 {} {}", has, tok.get());
    let t = cpuid_bogus_combo::init();
    println!("combo {}", t.get() == cpuid_bogus_combo::get());
}
