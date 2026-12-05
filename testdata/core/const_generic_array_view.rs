// Impl-level const generics in array types, and element pointers viewed
// as array pointers.
struct W<'a, const N: usize> {
    v: &'a [i32],
}
impl<'a, const N: usize> W<'a, N> {
    fn a(&self) -> &'a [i32; N] {
        let p = self.v.as_ptr() as *const _;
        unsafe { &*p }
    }
    fn b(&self) -> Option<&'a [i32; N]> {
        let p = self.v.as_ptr() as *const _;
        Some(unsafe { &*p })
    }
    fn c(&self) -> Option<&'a [i32; N]> {
        let p = self.v.as_ptr() as *const [i32; N];
        Some(unsafe { &*p })
    }
    fn zeros(&self) -> [u8; N] {
        [0; N]
    }
}

struct Chunks<'a, const N: usize> {
    v: &'a [i32],
}
impl<'a, const N: usize> Iterator for Chunks<'a, { N }> {
    type Item = [i32; N];
    fn next(&mut self) -> Option<[i32; N]> {
        if self.v.len() < N {
            return None;
        }
        let (fst, rest) = self.v.split_at(N);
        self.v = rest;
        let mut out = [0; N];
        out.copy_from_slice(fst);
        Some(out)
    }
}

fn chunks<const N: usize>(v: &[i32]) -> Chunks<'_, N> {
    Chunks { v }
}

const TWO: usize = 2;

fn main() {
    let v = [1, 2, 3, 4, 5];
    let w: W<'_, 2> = W { v: &v[1..] };
    println!("{:?} {:?} {:?} {:?}", w.a(), w.b(), w.c(), w.zeros());
    for c in chunks::<TWO>(&v) {
        println!("{:?}", c);
    }
    for c in chunks::<3>(&v) {
        println!("{:?}", c);
    }
}
