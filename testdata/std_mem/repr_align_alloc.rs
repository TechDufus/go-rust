// #[repr(align(N))]: align_of / size_of report N, and Box allocations of
// the type (alone or as a field) are N-aligned, as crossbeam's pointer
// tagging on CachePadded requires.
#[repr(align(128))]
struct Padded<T> {
    v: T,
}

struct Node {
    a: u64,
    b: Padded<u8>,
}

fn main() {
    println!("{} {}", std::mem::align_of::<Padded<u8>>(), std::mem::size_of::<Padded<u8>>());
    println!("{} {}", std::mem::align_of::<Node>(), std::mem::size_of::<Node>());
    let mut ok = true;
    for i in 0..64 {
        let b = Box::new(Padded { v: i as u8 });
        let p = &*b as *const Padded<u8> as usize;
        ok &= p % 128 == 0 && b.v == i as u8;
        let n = Box::new(Node { a: i, b: Padded { v: 1 } });
        let q = &*n as *const Node as usize;
        ok &= q % 128 == 0 && n.a == i && n.b.v == 1;
    }
    println!("{}", ok);
}
