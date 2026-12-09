// Box<[T]>::into_vec after Vec::into_boxed_slice: elements move (each
// dropped once), and the Vec grows normally afterwards.
struct N(u8);
impl Drop for N {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn main() {
    let b: Box<[u32]> = vec![1, 2, 3].into_boxed_slice();
    let mut v = b.into_vec();
    v.push(4);
    println!("{:?} {}", v, v.len());
    let nb: Box<[N]> = vec![N(1), N(2)].into_boxed_slice();
    let mut nv = nb.into_vec();
    nv.push(N(3));
    println!("len {}", nv.len());
    drop(nv);
    println!("end");
}
