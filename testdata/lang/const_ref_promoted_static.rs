// `&CONST`, `&CONST[i]` and a block-local `&ALIGNED.tags` returned as `&'static`
// borrow a promoted static, not a stack temporary (hashbrown's
// Group::static_empty): the reference stays valid after the fn returns.
#[derive(Clone, Copy, Debug)]
struct Tag(u8);

fn static_empty() -> &'static [Tag; 4] {
    #[repr(C)]
    struct Aligned {
        _align: [u64; 0],
        tags: [Tag; 4],
    }
    const ALIGNED: Aligned = Aligned { _align: [], tags: [Tag(0xFF); 4] };
    &ALIGNED.tags
}

const TABLE: [u32; 3] = [7, 8, 9];

fn table() -> &'static [u32; 3] {
    &TABLE
}

fn first() -> &'static u32 {
    &TABLE[0]
}

fn deep(n: u32) -> u64 {
    if n == 0 {
        return 0;
    }
    let buf = [n as u64; 16];
    buf.iter().sum::<u64>() + deep(n - 1)
}

fn main() {
    let e = static_empty();
    let t = table();
    let f = first();
    println!("{}", deep(50));
    println!("{:?} {:?} {}", e, t, f);
}
