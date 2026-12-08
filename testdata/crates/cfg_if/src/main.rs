cfg_if::cfg_if! {
    if #[cfg(target_pointer_width = "64")] {
        fn width() -> u32 { 64 }
    } else if #[cfg(target_pointer_width = "32")] {
        fn width() -> u32 { 32 }
    } else {
        fn width() -> u32 { 0 }
    }
}

cfg_if::cfg_if! {
    if #[cfg(feature = "nope")] {
        const NAME: &str = "nope";
    } else {
        const NAME: &str = "default";
    }
}

fn main() {
    println!("{} {}", width(), NAME);
}
