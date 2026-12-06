// A block followed only by statements #[cfg] removes is the function's tail.
fn f(v: u64) -> u64 {
    #[cfg(not(target_arch = "aarch64"))]
    {
        v + 1
    }
    #[cfg(target_arch = "aarch64")]
    {
        v + 2
    }
}

fn g() -> &'static str {
    let s = "tail";
    #[cfg(target_os = "linux")]
    {
        s
    }
    #[cfg(not(target_os = "linux"))]
    {
        "other"
    }
}

fn main() {
    println!("{} {}", f(1), g());
}
