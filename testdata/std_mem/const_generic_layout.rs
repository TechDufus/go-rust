// size_of / align_of of types with const generic arrays (`[u8; N]` with N
// bound by the type's argument), packed and generic structs.
#[repr(transparent)]
#[derive(Clone, Copy)]
struct Raw<const N: usize>(pub [u8; N]);

#[repr(C, packed)]
struct P {
    a: u8,
    b: Raw<2>,
}

struct G<T> {
    t: T,
    n: u8,
}

fn sz<T>() -> usize {
    std::mem::size_of::<T>()
}

fn main() {
    println!("{} {}", std::mem::size_of::<Raw<2>>(), std::mem::align_of::<Raw<2>>());
    println!("{} {}", std::mem::size_of::<Raw<4>>(), sz::<Raw<3>>());
    println!("{} {}", std::mem::size_of::<P>(), sz::<[Raw<2>; 3]>());
    println!("{} {}", sz::<G<u32>>(), sz::<G<Raw<2>>>());
    println!("{} {}", sz::<(u8, u32, u16)>(), sz::<Option<Raw<2>>>());
}
