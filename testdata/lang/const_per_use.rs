// Every use of a const is its own value: consts built from consts, Copy
// aggregates modified after copying, and a Cell / Vec const whose state
// must not carry over to the next use. (Natively a const is computed once
// and copied; sha2's K32X4 from K32 stays linear in size.)
use std::cell::Cell;

const K: [u32; 4] = [1, 2, 3, 4];
const KX: [[u32; 2]; 2] = [[K[3], K[2]], [K[1], K[0]]];
const TABLE: &[u16] = &[10, 20, 30];
const COUNTER: Cell<u32> = Cell::new(5);
const EMPTY: Vec<u8> = Vec::new();
const UNIT: () = ();
const DANGLING: *const u16 = std::ptr::NonNull::dangling().as_ptr();

#[derive(Debug, Clone, Copy)]
struct P {
    a: u8,
    b: [u8; 2],
}
const fn mk(a: u8) -> P {
    P { a, b: [a + 1, a + 2] }
}
const PS: [P; 2] = [mk(1), mk(10)];

fn sum() -> u32 {
    let mut s = 0;
    for row in KX {
        for v in row {
            s += v;
        }
    }
    s
}

fn main() {
    let mut k = K;
    k[0] = 100;
    println!("{:?} {:?} {:?}", k, K, KX);
    println!("{} {}", sum(), sum());
    println!("{:?} {}", TABLE, TABLE.len());
    let c = COUNTER;
    c.set(9);
    println!("{} {}", c.get(), COUNTER.get());
    let mut ps = PS;
    ps[1].a = 0;
    println!("{:?} {:?}", ps, PS[1]);
    let mut v = EMPTY;
    v.push(1);
    println!("{:?} {:?}", v, EMPTY);
    println!("{:?} {}", UNIT, DANGLING.is_null());
}
