// unreachable_patterns over integer arrays and slices whose element type is
// an unsuffixed literal, byte string patterns, and constants whose value is
// built from literals (`const X: &[u8; 1] = &[4]`), also slices reached
// through `&*vec`.
#![deny(unreachable_patterns)]
fn a() {
    let homura = [1, 2, 3];
    match homura {
        [1, ref _madoka, 3] => (),
        [1, 2, 3] => (),
        [_, _, _] => (),
    }
}
fn b() {
    let buf = &[0, 1, 2, 3];
    match buf {
        b"AAAA" => {}
        &[0x41, 0x41, 0x41, 0x41] => {}
        _ => {}
    }
}
fn c() {
    const BAR: &[u8; 1] = &[4];
    match &[99] {
        [0x00] => (),
        [4] => (),
        BAR => (),
        b"a" => (),
        _ => (),
    }
}
fn d() {
    let sl = vec![1, 2, 3];
    match &*sl {
        &[] => 0,
        &[a, b, c] => 3,
        &[a, ref rest @ ..] => a,
        &[10, a, ref rest @ ..] => 10,
    };
}
// fine: every arm reachable
fn e() {
    const M: &[u32] = &[4, 5, 6, 7];
    let s = &[0x00; 4][..];
    match s {
        [0x00, 0x00, 0x00, 0x00] => (),
        M => (),
        [4, 5, 6, 8] => (),
        _ => (),
    }
    match [1, 2] {
        [1, x] => (),
        [x, 1] => (),
        _ => (),
    }
}
fn main() {}
