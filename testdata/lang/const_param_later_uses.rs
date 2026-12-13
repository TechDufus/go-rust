// A const generic parameter fixed only by a later use: an annotation, an
// irrefutable array pattern, a comparison with an array of known length, or
// an explicit argument through a default type parameter (`T = [u8; N]`);
// and a `*const _` cast whose pointee is fixed by the `&[i32; N]` it is
// returned as, inside an Option.
struct Foo<const N: usize, T = [u8; N]>(T);

impl<const N: usize> Foo<N> {
    fn new() -> Self {
        Foo([0; N])
    }
}

fn view<const N: usize>(v: &[i32]) -> Option<&[i32; N]> {
    let p = v.as_ptr() as *const _;
    if v.len() < N {
        return None;
    }
    Some(unsafe { &*p })
}

fn main() {
    println!("{}", Foo::new().0 == [0; 4]);
    let x: [u8; 3] = Foo::new().0;
    println!("{:?}", x);
    let f = Foo::new();
    let [a, b, c, d, e] = f.0;
    println!("{} {} {} {} {}", a, b, c, d, e);
    let g: Foo<2> = Foo::new();
    println!("{:?}", g.0);
    let v = [1, 2, 3, 4, 5];
    println!("{:?} {:?}", view::<2>(&v[1..]), view::<9>(&v));
}
