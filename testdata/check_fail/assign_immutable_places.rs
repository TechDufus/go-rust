//~ E0594
struct T {
    v: u32,
}
struct P<'a> {
    pointer: &'a mut u32,
}
static FOO: u32 = 1;
static BUF: [u8; 2] = [0; 2];
fn f(v: &u32, t: &T, s: &P, ptr: *const u32, m: &mut T, n: &mut u32) {
    *v -= 1;
    t.v += 1;
    *s.pointer += 1;
    unsafe { *ptr = 3 };
    m.v = 2;
    *n = 3;
}
fn main() {
    FOO = 6;
    BUF[0] = 2;
    let items = vec![T { v: 1 }];
    for item in &items {
        item.v = 3;
    }
    for item in items.iter() {
        let r = item;
        r.v += 1;
    }
    // fine: mutable places
    static mut COUNT: u32 = 0;
    unsafe { COUNT = 1 };
    let mut ms = vec![T { v: 1 }];
    for item in ms.iter_mut() {
        item.v = 2;
    }
    for item in &mut ms {
        item.v = 3;
    }
    let mut x = 0;
    let r = &mut x;
    *r = 1;
    let mut y = 0;
    let p: *mut u32 = &mut y;
    unsafe { *p = 2 };
}
