use std::mem::size_of;

struct Gated {
    #[cfg(any())]
    hidden: String,
    kept: u16,
    #[cfg(not(any()))]
    also_kept: u16,
}

struct OnlyHidden {
    #[cfg(any())]
    hidden: u64,
}

enum Choice {
    One,
    #[cfg(any())]
    Never(u64),
    Two(u8),
}

fn main() {
    let g = Gated { kept: 1, also_kept: 2 };
    println!("{} {}", g.kept, g.also_kept);
    let _o = OnlyHidden {};
    println!("{} {} {}", size_of::<Gated>(), size_of::<OnlyHidden>(), size_of::<Choice>());
    match Choice::Two(3) {
        Choice::One => println!("one"),
        Choice::Two(n) => println!("two {}", n),
    }
}
