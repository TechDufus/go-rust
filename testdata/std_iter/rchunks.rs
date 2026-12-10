// rchunks / rchunks_exact (and _mut): chunks taken from the end, the exact
// form's remainder is the leading prefix.
fn main() {
    let v = [1u8, 2, 3, 4, 5, 6, 7];
    for c in v.rchunks(3) {
        print!("{:?} ", c);
    }
    println!();
    let mut it = v.rchunks_exact(2);
    for c in it.by_ref() {
        print!("{:?} ", c);
    }
    println!("rem {:?}", it.remainder());
    let w: Vec<u32> = v.rchunks_exact(3).map(|c| u32::from_le_bytes([c[0], c[1], c[2], 0])).collect();
    println!("{:?}", w);
    let mut m = vec![10i32, 20, 30, 40, 50];
    for c in m.rchunks_mut(2) {
        c[0] += 1;
    }
    for c in m.rchunks_exact_mut(4) {
        c[3] *= 2;
    }
    println!("{:?}", m);
    let e: [u8; 0] = [];
    println!("{} {}", e.rchunks(4).count(), v.rchunks_exact(8).remainder().len());
}
