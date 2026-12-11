// `[(h, 0, ptr::null()); N]` takes its element type from later uses: a
// module-path call `crate::internal::sel(&mut s)` taking `&mut [(&dyn H, usize,
// *const u8)]`, or an element assignment `t[i] = (r, 1usize, p as *const u8)`
// (crossbeam-channel's `select!`).
trait H {
    fn id(&self) -> usize;
}
struct A(usize);
impl H for A {
    fn id(&self) -> usize {
        self.0
    }
}

mod internal {
    use super::H;
    pub fn sel(hs: &mut [(&dyn H, usize, *const u8)]) -> usize {
    let mut t = 0;
    for (h, i, p) in hs.iter() {
        t += h.id() * 10 + i + if p.is_null() { 0 } else { 100 };
    }
    t
}
}

fn main() {
    let a = A(3);
    let b = A(4);
    let h0: &dyn H = &A(0);
    let mut s = [(h0, 0, std::ptr::null()); 3];
    s[1] = (&a, 1, &a as *const A as *const u8);
    s[2] = (&b, 2, &b as *const A as *const u8);
    println!("{}", crate::internal::sel(&mut s));
    let mut t = [(h0, 0, std::ptr::null()); 2];
    t[1] = (&b, 1usize, &b as *const A as *const u8);
    println!("{}", crate::internal::sel(&mut t));
}
